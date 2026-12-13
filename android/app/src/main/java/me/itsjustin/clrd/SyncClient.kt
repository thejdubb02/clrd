package me.itsjustin.clrd

import okhttp3.OkHttpClient
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import kotlin.random.Random

/** A card created while the phone was offline still counts as a new alert this long after it was sent (#1067). */
const val FRESH_ALERT_MS = 5 * 60_000L

/** Where synced state lives. Room in the app, a map in tests. */
interface Store {
    fun lastSeq(): Long

    /**
     * Save these rows and the new last seq in one go, then update the tray for the rows that were kept.
     * A row older than the one already saved is dropped. `seq = 0` leaves the cursor where it is.
     * [quiet] posts to the tray without a sound (part of a replay that is not finished).
     * [again] is a live `repeat` event: an active row alerts again even while it is showing.
     * [answer] is the server's row after it took this phone's own queued action (a state change, never a mark).
     * [shown] (#589): cards a replay hid and then showed again, with the seq of the show. A fresh alert, even
     * while showing, unless that show is this phone's own change.
     * [alerts]: cards that are a new alert and may open the full-screen alert: a live `created`, `repeat` or snooze end,
     * or a replayed `created` younger than [FRESH_ALERT_MS] (#1067).
     */
    fun apply(notifs: Collection<Notif>, seq: Long, quiet: Boolean = false, again: Boolean = false, answer: Boolean = false, shown: Map<String, Long> = emptyMap(), alerts: Set<String> = emptySet(), quietIds: Set<String> = emptySet())

    /**
     * Said just before [apply] for a live event, never for a replay (#598): the inbox may move these cards.
     * [arrive] is a new message, a repeat or a snooze ending, as on the web.
     */
    fun live(notifs: Collection<Notif>, arrive: Boolean) {}

    /**
     * After a `reset`: the open list from the server replaces everything known, and [epoch] is saved.
     * When [epoch] differs from the saved one the list comes from another database, so no old row is kept.
     */
    fun replaceAll(open: List<Notif>, seq: Long, epoch: String = "")

    /** The id of the server database our seq belongs to (docs/SPEC.md section 3); "" when none is saved yet. */
    fun epoch(): String
    fun saveEpoch(epoch: String)

    /** The `by_id` this phone's marks get, from `ready` (docs/SPEC.md section 3), so a card can show which mark is ours. */
    fun saveMarkId(id: String) {}

    fun pending(): List<Pending>
    fun removePending(p: Pending)

    /**
     * How a reply tap ended when it did not simply count (#330): `confirm` (sent to an allowed device
     * to confirm), `approve_denied`, `own_request`, `conflict` (the question changed) or `bad_request` (typed text refused, #153).
     * Marks [p] told first, so a resend, even after a restart, does not say it again (#383).
     */
    fun replyOutcome(p: Pending, outcome: String) {}

    /** Held while [flushPending] sends this queue; every store of one server returns the same lock. One shared lock unless overridden. */
    val sendLock: Any get() = sharedSendLock
}

private val sharedSendLock = Any()

/**
 * Holds the WebSocket from docs/SPEC.md section 3.
 *
 * Every connect opens `/api/v1/ws?since=<last seq>` and sends queued user actions alongside, on their
 * own thread, so a send that hangs or keeps failing never holds back events from other devices.
 * Replayed events are coalesced per notification until `ready`, so a phone that was
 * offline does not buzz for things that were already cleared elsewhere. Slow replays stay quiet.
 * A replay at the 500-row memory limit is saved quietly in parts once a probe confirms the epoch;
 * another database resets to its open list. Otherwise the replay reaches the store only after `ready`.
 * Socket state is touched only on [exec], one thread, so there are no locks.
 */
class SyncClient(
    private val http: OkHttpClient,
    private val api: Api,
    private val store: Store,
    private val onStatus: (Status) -> Unit = {},
    private val onSettings: (JSONObject) -> Boolean = { false },
    private val onDevices: () -> Unit = {},
    private val baseDelayMs: Long = 1_000,
    private val flushRetryMs: Long = 30_000,
    private val replayQuietMs: Long = 5_000,
    private val exec: ScheduledExecutorService = Executors.newSingleThreadScheduledExecutor(),
    private val localApi: Api? = null,
) {
    enum class Status { CONNECTING, CONNECTED, OFFLINE, BUSY, AUTH_FAILED }

    @Volatile internal var readyLocalApi: Api? = null
        private set
    internal fun currentApi() = readyLocalApi ?: api
    private var streamApi = api
    private var ws: WebSocket? = null
    private var gen = 0 // bumps on every new socket; callbacks from an old one are ignored
    private var attempt = 0
    @Volatile private var stopped = false
    private val saveLock = Any() // held from the stopped check to the end of each socket save; see [saved]
    private var retryTask: ScheduledFuture<*>? = null
    private val sender = Executors.newSingleThreadExecutor() // sends queued actions, in order
    private var flushRetry: ScheduledFuture<*>? = null // touched only on [sender]
    private var flushNotBefore = 0L // System.nanoTime(); a busy server's Retry-After for sends, touched only on [sender]
    private var connectNotBefore = 0L // the same for the socket, touched only on [exec]

    @Volatile private var streamConfirmed = false
    private var replaying = false
    private val buffer = LinkedHashMap<String, Notif>()
    private val marks = LinkedHashMap<String, Notif>() // replayed marks on cards not in [buffer]: saved quietly with it, after `ready` checks the epoch
    private var bufferSeq = 0L
    // #589: cards a buffered event hid, and the seq of the event that showed each one again (a fresh alert on `ready`).
    private val hid = HashSet<String>()
    private val shown = HashMap<String, Long>()
    private val checksOnly = mutableSetOf<String>()
    private val fresh = HashSet<String>() // #1067: cards created while offline, recently enough to still be an alert
    private var replayEpochOk = false // this socket's database was probed and is ours, so a full buffer may be saved
    private var replayQuiet = false // part of this replay was already saved quietly, so the rest is too

    /** Runs on the sync thread unless stopped. Once stop() has run, calls are dropped, never thrown. */
    private fun post(f: () -> Unit) { runCatching { exec.execute { if (!stopped) f() } } }

    private fun later(ms: Long, f: () -> Unit) = runCatching { exec.schedule({ if (!stopped) f() }, ms, TimeUnit.MILLISECONDS) }.getOrNull()

    fun start() = post { connect() }

    /** Safe to call more than once, from any thread. */
    fun stop() {
        // Set here, not on the thread, so nothing queued after this call can send. The lock waits
        // out a save already past its check, so none lands after a new client has started.
        synchronized(saveLock) { stopped = true; readyLocalApi = null }
        runCatching {
            exec.execute {
                gen++
                ws?.close(1000, null)
                ws = null
                exec.shutdownNow() // drop delayed reconnects and replay timers after closing on the owning thread
            }
        }
        exec.shutdown()
        sender.shutdown()
    }

    /**
     * The network came back: skip the rest of the backoff wait. [force] also drops a live socket,
     * for a switch (Wi-Fi to cellular) that leaves the old one half open.
     */
    fun kick(force: Boolean = false) {
        post {
            if (ws != null && !force) return@post
            if (ws == null && System.nanoTime() < connectNotBefore) return@post // the server asked us to wait
            ws?.cancel()
            ws = null
            retryTask?.cancel(false)
            attempt = 0
            connect()
        }
    }

    /** A user action was queued: try to send it now. A failure retries every 30 s, and on every connect. */
    fun flushSoon() {
        runCatching {
            sender.execute {
                if (stopped || System.nanoTime() < flushNotBefore) return@execute // a retry is already set for then
                flushRetry?.cancel(false)
                try {
                    val route = currentApi()
                    val confirmed = store.epoch().takeIf { streamConfirmed && route === currentApi() }
                    flushPending(store, route, confirmed) { !stopped }
                } catch (e: IOException) {
                    // A rejected token will not fix itself; the next connect reports it as AUTH_FAILED.
                    val wait = maxOf(flushRetryMs, (e as? HttpError)?.retryAfterMs ?: 0)
                    flushNotBefore = System.nanoTime() + ((e as? HttpError)?.retryAfterMs ?: 0) * 1_000_000
                    if (!stopped && !(e is HttpError && e.isAuth)) flushRetry = later(wait) { flushSoon() }
                }
            }
        }
    }

    private fun connect(tryLocal: Boolean = true) {
        if (stopped) return
        streamConfirmed = false
        readyLocalApi = null
        onStatus(Status.CONNECTING)
        streamApi = if (tryLocal && localApi?.matchesEpoch(store.epoch()) == true) localApi else api
        if (stopped) return
        if (streamApi === api) flushSoon()
        val myGen = ++gen
        replaying = true
        buffer.clear()
        marks.clear()
        hid.clear()
        shown.clear()
        fresh.clear()
        checksOnly.clear()
        replayQuiet = false
        replayEpochOk = false
        bufferSeq = 0 // or a silent new socket would save the dropped replay's cursor with none of its rows
        ws = (if (streamApi === api) http else streamApi.http).newWebSocket(streamApi.wsRequest(store.lastSeq()), object : WebSocketListener() {
            override fun onMessage(webSocket: WebSocket, text: String) = onThread(myGen) {
                // A frame we cannot read must not be skipped: the cursor would move past it. Reconnect and replay.
                try { handle(text) } catch (e: Exception) { fail(e as? IOException ?: IOException("bad frame", e)) }
            }
            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) { webSocket.close(1000, null) }
            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) = onThread(myGen) {
                // Unlinked or revoked: the server says so in the close reason, so report it now instead of after a retry.
                fail(if (reason == "token revoked") HttpError(401, reason) else IOException("closed $code"))
            }
            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) = onThread(myGen) {
                fail(response?.let { HttpError(it.code, "ws upgrade", retryAfterMs(it)) } ?: IOException(t))
            }
        })
        later(replayQuietMs) { if (myGen == gen && replaying) replayQuiet = true }
    }

    private fun onThread(myGen: Int, f: () -> Unit) {
        post { if (myGen == gen && !stopped) f() }
    }

    /** Runs a save only while this client is not stopped: a restart's new client may already have saved newer rows. */
    private inline fun saved(f: () -> Unit) = synchronized(saveLock) { if (!stopped) f() }

    private fun handle(text: String) {
        val o = JSONObject(text)
        when (o.optString("type")) {
            "created", "updated", "state", "repeat" -> {
                val n = Notif.fromJson(o.getJSONObject("notification"))
                val seq = o.optLong("seq", n.seq)
                val checkOnly = o.optBoolean("check_only")
                if (replaying) {
                    if (!checkOnly) checksOnly -= n.id
                    else if (n.id !in buffer) checksOnly += n.id
                    when {
                        n.state == Notif.SNOOZED || n.isFinal && !n.retainedRecovery -> { hid += n.id; shown -= n.id }
                        // Only the event that brings it back is the show: a later edit or repeat carries it forward.
                        n.state == Notif.ACTIVE && n.id in hid && !checkOnly && o.optString("type") != "repeat" -> { hid -= n.id; shown[n.id] = seq }
                    }
                    if (o.optString("type") == "created" && System.currentTimeMillis() - n.createdAt < FRESH_ALERT_MS) fresh += n.id
                    buffer.remove(n.id) // re-insert so order follows the latest event
                    buffer[n.id] = n
                    bufferSeq = maxOf(bufferSeq, seq)
                    if (buffer.size + marks.size >= 500) overflow()
                } else {
                    val type = o.optString("type")
                    saved {
                        val alert = type == "created" || type == "repeat" || o.optString("via") == "snooze_end"
                        store.live(listOf(n), alert)
                        store.apply(listOf(n), seq, quiet = checkOnly, again = type == "repeat", alerts = if (alert) setOf(n.id) else emptySet()) // a missed repeat in a replay does not ring
                    }
                }
            }
            "mark" -> { // someone saw or actioned it: the card updates quietly and a card hidden on this phone stays hidden
                val n = Notif.fromJson(o.getJSONObject("notification"))
                val seq = o.optLong("seq", n.seq)
                if (replaying) {
                    // Only the marks change: the earlier event in this replay still decides whether it rings.
                    // The mark's seq too, or a row from before it (our own action's answer) counts as newer and drops the mark.
                    buffer[n.id]?.let { buffer[n.id] = it.copy(marks = n.marks, seq = n.seq) } ?: run { marks[n.id] = n }
                    bufferSeq = maxOf(bufferSeq, seq)
                    if (buffer.size + marks.size >= 500) overflow()
                } else {
                    saved { store.apply(listOf(n), seq, quiet = true) }
                }
            }
            "ready" -> {
                // Checked before anything replayed is trusted: another epoch means the seq numbers
                // belong to another database, which is handled exactly like `reset`.
                val epoch = o.optString("epoch")
                val saved = store.epoch()
                if (streamApi === localApi && epoch != saved) return fail(IOException("local server database changed"))
                if (epoch.isNotEmpty() && saved.isNotEmpty() && epoch != saved) return reset()
                if (epoch.isNotEmpty() && saved.isEmpty()) store.saveEpoch(epoch)
                o.optString("mark_id").takeIf { it.isNotEmpty() }?.let(store::saveMarkId) // absent from a server older than #451
                // Events this token cannot see still move the cursor, or a filtered token
                // falls behind retention and resets on every reconnect.
                bufferSeq = maxOf(bufferSeq, o.optLong("seq"))
                endReplay()
                onDevices() // changes while offline send no devices message; the server expects a reload on ready
            }
            "reset" -> reset()
            // Sent on every connect and on every change. True means the phone began following a set, so reload what it shows (#764).
            "settings" -> o.optJSONObject("settings")?.let { if (onSettings(it)) reset() }
            "devices", "device" -> onDevices() // "device": a signed-out row reconnected (#1012). "devices": a linked device connected, dropped or had its approve setting changed (#345)
            // Unknown types (pings, future additions) are ignored on purpose.
        }
    }

    /**
     * The buffer is full before `ready`. Its rows reach the store only once the server's database is
     * confirmed as ours (the same check `ready` makes): then they are saved quietly in parts and the
     * phone keeps its history. Another database resets to its open list; a failed probe retries.
     */
    private fun overflow() {
        if (!replayEpochOk) {
            val epoch = try { streamApi.probeEpoch() } catch (e: IOException) { return fail(e) }
            val saved = store.epoch()
            if (streamApi === localApi && epoch != saved) return fail(IOException("local server database changed"))
            if (epoch.isNotEmpty() && saved.isNotEmpty() && epoch != saved) return reset()
            replayEpochOk = true
        }
        replayQuiet = true // a later event in the replay may still clear these
        applyBuffer(quiet = true)
    }

    private fun endReplay() {
        applyBuffer(quiet = replayQuiet)
        replaying = false
        attempt = 0
        if (streamApi === localApi) saved { readyLocalApi = localApi }
        streamConfirmed = true
        flushSoon()
        onStatus(Status.CONNECTED)
    }

    private fun applyBuffer(quiet: Boolean = false) = saved {
        if (marks.isNotEmpty()) { // before the buffer, which holds newer copies of the same cards
            store.apply(marks.values.toList(), 0, quiet = true) // 0: the cursor moves with the buffer
            marks.clear()
        }
        if (buffer.isEmpty() && bufferSeq <= store.lastSeq()) return@saved
        store.apply(buffer.values.toList(), bufferSeq, quiet, shown = if (quiet) emptyMap() else shown.toMap(), alerts = if (quiet) emptySet() else fresh.toSet(), quietIds = checksOnly.toSet())
        buffer.clear()
        hid.clear()
        shown.clear()
        fresh.clear()
        checksOnly.clear()
    }

    /**
     * The server no longer has events back to our seq, or it runs on another database (a new
     * epoch): take its open list as the truth.
     * The spec lets the socket stay open after `reset`, but a fresh connect from the list's seq
     * is simpler and also right for servers that close it.
     */
    private fun reset() {
        streamConfirmed = false
        gen++
        ws?.close(1000, null)
        ws = null
        try {
            val (open, seq, epoch) = streamApi.listOpen()
            if (streamApi === localApi && epoch != store.epoch()) return fail(IOException("local server database changed"))
            synchronized(saveLock) {
                if (stopped) return // a restart while the list was on its way: the new client may have saved newer rows since
                store.replaceAll(open, seq, epoch)
            }
        } catch (e: IOException) {
            return fail(e)
        } // a malformed list throws past here to onMessage, which reconnects
        connect()
    }

    private fun fail(e: IOException) {
        streamConfirmed = false
        ws?.cancel() // still open after a bad frame
        ws = null
        gen++
        if (stopped) return
        if (streamApi === localApi) {
            connect(tryLocal = false)
            return
        }
        if (e is HttpError && e.isAuth) {
            onStatus(Status.AUTH_FAILED) // a bad token will not fix itself; Settings restarts us
            return
        }
        val busy = e is HttpError && e.isBusy
        onStatus(if (busy) Status.BUSY else Status.OFFLINE)
        val delay = minOf(60_000L, baseDelayMs shl minOf(attempt, 6))
        attempt++
        val wait = delay / 2 + Random.nextLong(delay / 2 + 1)
        connectNotBefore = System.nanoTime() + ((e as? HttpError)?.retryAfterMs ?: 0) * 1_000_000
        retryTask = later(maxOf(wait, (e as? HttpError)?.retryAfterMs ?: 0)) { connect() } // never sooner than the server asked
    }
}

/** How a queued action was made ("" for one queued before it was recorded). */
private fun viaOf(p: Pending) = runCatching { JSONObject(p.body).optString("via") }.getOrDefault("")

/**
 * Send queued user actions in order. A 4xx that retrying cannot fix (404, 409) drops the action
 * and saves the server's current row; anything else, the fetch of that row included, throws and
 * leaves it queued.
 *
 * The server answers with the row after the change. It is saved before the action leaves the
 * queue, so an older event replayed after the send cannot bring a dismissed row back.
 * One sender at a time per server ([Store.sendLock], #860): a stopped client's sender stops at [live]
 * instead of sending again what its replacement already sent, and another server never waits on it.
 */
fun flushPending(store: Store, api: Api, confirmedEpoch: String? = null, live: () -> Boolean = { true }): Unit = synchronized(store.sendLock) {
    val epoch = store.epoch()
    val sameDb = { store.epoch() == epoch }
    val current = { live() && sameDb() }
    var checked = epoch.isEmpty() || epoch == confirmedEpoch
    // Several dismisses in a row (a stack swiped away, #108) go out as one clear call, wherever they
    // are in the queue (#425), so an Ack queued first does not split it. In order, so a later reopen
    // of the same row still lands after its dismiss. One via per run, so the server logs each clear
    // the way it was made (#267).
    while (current()) {
        val queue = store.pending()
        val via = queue.firstOrNull()?.let(::viaOf) ?: return
        if (!checked) {
            // Without a ready stream, the read-only REST probe also covers standalone tray sends.
            if (api.probeEpoch() != epoch) throw IOException("could not confirm the queued actions' database")
            checked = true
            if (!current()) return
        }
        val run = queue.takeWhile { it.action == "dismiss" && viaOf(it) == via }
        if (run.size > 1) {
            val sent = try {
                val body = JSONObject().put("ids", JSONArray(run.map { it.notifId }))
                if (via.isNotEmpty()) body.put("via", via)
                api.post("/api/v1/notifications/clear", body.toString())
                true
            } catch (e: HttpError) {
                if (!e.dropsAction) throw e
                false // refused as a batch: sent one by one below
            }
            if (sent) {
                if (!sameDb()) return
                run.forEach(store::removePending)
                continue
            } // the server's events bring the rows themselves
        }
        for (p in run.ifEmpty { queue.take(1) }) {
            if (!current()) return
            sendOne(store, api, p, sameDb)
        }
    }
}

/** Send one queued action and save the server's row; see [flushPending]. */
private fun sendOne(store: Store, api: Api, p: Pending, sameDb: () -> Boolean) {
    var mine = true // the row after our own action: the person just tapped it, so no sound
    var changed = true // the server took the action, so the row it sends back is our own change (#550)
    val answer = try {
        api.action(p).let { body ->
            if (!sameDb()) return
            // An ask device gets back the confirm prompt (202), not the question: the question stays unanswered.
            val prompt = p.action == "reply" && runCatching { JSONObject(body).optString("id") }.getOrNull().orEmpty().let { it.isNotEmpty() && it != p.notifId }
            if (!prompt) body else {
                // Prompt and message first: a failed fetch below resends the tap, and the server answers it with the same prompt.
                val row = try { Notif.fromJson(JSONObject(body)) }
                catch (e: org.json.JSONException) { throw IOException("bad approval prompt", e) }
                catch (e: java.time.format.DateTimeParseException) { throw IOException("bad approval prompt", e) }
                store.apply(listOf(row), 0, quiet = true)
                if (!p.told) store.replyOutcome(p, "confirm")
                changed = false // the question waits for the confirm, so the row fetched below is not our change
                try { api.get("/api/v1/notifications/${p.notifId}") } catch (g: HttpError) { if (!g.dropsAction) throw g; null }
            }
        }
    } catch (e: HttpError) {
        if (!e.dropsAction) throw e
        if (!sameDb()) return
        changed = false
        val denied = if (e.reason == "approve_denied" || e.reason == "own_request") e.reason else "forbidden" // forbidden: this token may not
        // A refused tap is still the person's own: the row goes back quietly, with a message saying why.
        if (p.action == "reply" && e.code in setOf(400, 403, 409)) { if (!p.told) store.replyOutcome(p, when (e.code) { 409 -> "conflict"; 400 -> "bad_request"; else -> denied }) }
        else { mine = false; if (e.code == 403 && !p.told) store.replyOutcome(p, denied) }
        // Refused for good (409: it changed since the tap; 404: gone). The row shows our local guess,
        // so take the server's current row instead. A fetch that may work later throws and keeps the
        // action queued: the event that changed the row may already be behind the cursor.
        try { api.get("/api/v1/notifications/${p.notifId}") } catch (g: HttpError) { if (!g.dropsAction) throw g; null }
    }
    if (!sameDb()) return
    // A refused Undo leaves the queue before the server's row is saved, so it does not keep that row back (#993).
    val refusedUndo = !changed && p.action == "reopen"
    if (refusedUndo) store.removePending(p)
    answer?.let { runCatching { Notif.fromJson(JSONObject(it)) }.getOrNull() }?.let { store.apply(listOf(it), 0, quiet = mine, answer = changed) }
    if (!refusedUndo) store.removePending(p)
}
