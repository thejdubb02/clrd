package me.itsjustin.clrd

import okhttp3.OkHttpClient
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.concurrent.CopyOnWriteArrayList

/** A request path without the subscribed=mine every app request ends with (#764), for tests that match exact paths. */
val RecordedRequest.bare get() = path.orEmpty().replace(Regex("[?&]subscribed=mine$"), "")

/** Runs SyncClient against a fake clrd server: replay, reconnect, reset, queued actions, bad token. */
class SyncClientTest {
    private val server = MockWebServer()
    private val http = OkHttpClient()
    private val store = FakeStore()
    private val statuses = CopyOnWriteArrayList<SyncClient.Status>()
    private val wsSince = CopyOnWriteArrayList<String>()
    private val wsAt = CopyOnWriteArrayList<Long>() // System.nanoTime() of each connect, as the server saw it
    private val posts = CopyOnWriteArrayList<String>()
    private val postAt = CopyOnWriteArrayList<Long>()
    private val serverSockets = CopyOnWriteArrayList<WebSocket>()

    /** What the fake server sends on each WebSocket connect, by connect number. */
    private var onConnect: (Int, WebSocket) -> Unit = { _, _ -> }
    private var wsResponse: () -> MockResponse? = { null }
    private val lists = CopyOnWriteArrayList<String>()
    /** Open list page by `before` cursor (null = first page). */
    private var open: (String?) -> String = { """{"notifications":[],"seq":0}""" }
    private var client: SyncClient? = null
    /** Holds a "slow" POST open until the test lets it go. */
    private val release = java.util.concurrent.CountDownLatch(1)
    @Volatile private var slowAnswered = false
    /** Body of a successful POST, by path. The server answers an action with the changed row. */
    private var answer: (String) -> String = { "{}" }
    /** Body of GET /api/v1/notifications/{id}, or null for 404. */
    private var current: (String) -> String? = { null }
    private val gets = CopyOnWriteArrayList<String>()
    private val wsPaths = CopyOnWriteArrayList<String>()
    /** How many GETs of a row fail with 503 before they answer. */
    @Volatile private var getFails = 0

    @Before fun setUp() {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.bare
                return when {
                    path.startsWith("/api/v1/ws") -> {
                        wsAt += System.nanoTime()
                        wsSince += request.requestUrl!!.queryParameter("since")!!
                        wsPaths += request.path.orEmpty()
                        val n = wsSince.size
                        wsResponse() ?: MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                            override fun onOpen(webSocket: WebSocket, response: Response) { serverSockets += webSocket; onConnect(n, webSocket) }
                            // Answer the client's close as a real server does. A socket still opening when
                            // tearDown runs is not in serverSockets, and unanswered it held shutdown for 5 s (#421).
                            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) { webSocket.close(code, null) }
                        })
                    }
                    path.startsWith("/api/v1/notifications?state=open") -> {
                        lists += request.path.orEmpty()
                        MockResponse().setBody(open(request.requestUrl!!.queryParameter("before")))
                    }
                    request.method == "GET" && path.startsWith("/api/v1/notifications/") -> {
                        gets += path
                        if (gets.size <= getFails) return MockResponse().setResponseCode(503)
                        if (path.contains("noread")) return MockResponse().setResponseCode(403).setBody("""{"error":"token may not read","code":"forbidden"}""")
                        current(path.substringAfterLast('/'))?.let { MockResponse().setBody(it) }
                            ?: MockResponse().setResponseCode(404).setBody("""{"error":"not found"}""")
                    }
                    request.method == "POST" -> {
                        postAt += System.nanoTime()
                        posts += path
                        if (path.contains("flaky") && posts.count { it == path } == 1) MockResponse().setResponseCode(503)
                        else if (path.contains("busy") && posts.count { it == path } == 1) MockResponse().setResponseCode(429).setHeader("Retry-After", "1")
                        else if (path.contains("slow")) {
                            release.await(10, java.util.concurrent.TimeUnit.SECONDS)
                            slowAnswered = true
                            MockResponse().setBody("{}")
                        }
                        else if (path.contains("stale")) MockResponse().setResponseCode(409).setBody("""{"error":"changed"}""")
                        else if (path.contains("gone")) MockResponse().setResponseCode(404).setBody("""{"error":"not found"}""")
                        else if (path.contains("noact")) MockResponse().setResponseCode(403).setBody("""{"error":"token lacks the act scope","code":"forbidden"}""")
                        else if (path.contains("denied")) MockResponse().setResponseCode(403).setBody("""{"error":"no","code":"approve_denied"}""")
                        else if (path.contains("badtext")) MockResponse().setResponseCode(400).setBody("""{"error":"text over 1000 characters","code":"bad_request"}""")
                        else if (path.contains("asked-invalid") && posts.count { it == path } == 1) MockResponse().setResponseCode(202).setBody("""{"id":"prompt","created_at":"invalid"}""")
                        else if (path.contains("asked")) MockResponse().setResponseCode(202).setBody(notifJson("prompt", "active", 7))
                        else MockResponse().setBody(answer(path))
                    }
                    else -> MockResponse().setResponseCode(500)
                }
            }
        }
        server.start()
    }

    @After fun tearDown() {
        release.countDown()
        client?.stop()
        serverSockets.forEach { it.close(1001, null) }
        server.shutdown()
    }

    private val settings = CopyOnWriteArrayList<String>()
    @Volatile private var devices = 0

    private fun start(replayQuietMs: Long = 5_000, exec: java.util.concurrent.ScheduledExecutorService = java.util.concurrent.Executors.newSingleThreadScheduledExecutor()) {
        val api = Api(http, server.url("/").toString().trimEnd('/'), "tok")
        client = SyncClient(http, api, store, onStatus = { statuses += it }, onSettings = { settings += it.toString(); "\"filtered\":true" in it.toString() }, onDevices = { devices++ }, baseDelayMs = 20, flushRetryMs = 50, replayQuietMs = replayQuietMs, exec = exec)
            .also { it.start() }
    }

    @Test fun switchesAddressesWithoutLosingTheReplayCursor() {
        MockWebServer().use { local ->
            local.start()
            store.saveEpoch("same")
            store.apply(listOf(notif("first", "active", 4)), 4)
            val localBase = local.url("/").toString()
            local.enqueue(MockResponse().setBody("""{"epoch":"same"}"""))
            local.enqueue(MockResponse().withWebSocketUpgrade(object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    webSocket.send(ev(5, "second", "active"))
                    webSocket.send("""{"type":"ready","epoch":"same","seq":5}""")
                }
                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) { webSocket.close(code, null) }
            }))
            onConnect = { _, ws ->
                ws.send(ev(6, "third", "active"))
                ws.send("""{"type":"ready","epoch":"same","seq":6}""")
            }
            val api = Api(http, server.url("/").toString(), "tok")
            client = SyncClient(http, api, store, localApi = api.local(localBase)).also { it.start() }
            try {
                await { client!!.currentApi().base == localBase.trimEnd('/') }
                val probe = local.takeRequest(1, java.util.concurrent.TimeUnit.SECONDS)!!
                assertEquals("/api/v1/notifications?state=open&limit=1", probe.bare)
                val stream = local.takeRequest(1, java.util.concurrent.TimeUnit.SECONDS)!!
                assertEquals("4", stream.requestUrl!!.queryParameter("since"))
                assertEquals("Bearer tok", stream.getHeader("Authorization"))
                local.enqueue(MockResponse().setResponseCode(404))
                client!!.kick(force = true)
                await { store.lastSeq() == 6L }
                assertEquals(listOf("5"), wsSince)
                assertEquals(setOf("first", "second", "third"), store.rows.keys)
                assertEquals(listOf("first", "second", "third"), store.applies.flatten().map { it.id })
                assertEquals(api.base, client!!.currentApi().base)
            } finally {
                client?.stop()
            }
        }
    }

    @Test fun fallsBackWhenLocalWebSocketFailsAfterProbe() {
        MockWebServer().use { local ->
            local.start()
            store.saveEpoch("same")
            store.apply(emptyList(), 4)
            local.enqueue(MockResponse().setBody("""{"epoch":"same"}"""))
            local.enqueue(MockResponse().setResponseCode(403))
            onConnect = { _, ws -> ws.send("""{"type":"ready","epoch":"same","seq":4}""") }
            val api = Api(http, server.url("/").toString(), "tok")
            client = SyncClient(http, api, store, onStatus = { statuses += it }, localApi = api.local(local.url("/").toString())).also { it.start() }
            await { SyncClient.Status.CONNECTED in statuses }
            assertEquals(listOf("4"), wsSince)
            assertTrue(SyncClient.Status.AUTH_FAILED !in statuses)
            assertEquals(api.base, client!!.currentApi().base)
        }
    }

    @Test fun localProbeRejectsDifferentDatabaseAndRedirects() {
        MockWebServer().use { local ->
            local.start()
            val api = Api(http, server.url("/").toString(), "tok").local(local.url("/").toString())
            local.enqueue(MockResponse().setBody("""{"epoch":"other"}"""))
            local.enqueue(MockResponse().setResponseCode(302).setHeader("Location", server.url("/redirect")))
            assertTrue(!api.matchesEpoch("expected"))
            assertTrue(!api.matchesEpoch("expected"))
            assertEquals(0, server.requestCount)
            assertTrue(!api.matchesEpoch(""))
            assertEquals(2, local.requestCount)
        }
    }

    @Test fun aMarkFoldedIntoTheReplayKeepsItsSeq() { // so the answer to our own ack, sent before the mark, cannot drop it
        val mark = """"marks":[{"by":"stew","mark":"seen"}],"seq":7}"""
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(ev(6, "a", "acknowledged"))
                ws.send(ev(7, "a", "acknowledged").replace("\"state\",", "\"mark\",").replace("\"seq\":7}}", "$mark}"))
                ws.send("""{"type":"ready","seq":7}""")
            }
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        store.apply(listOf(notif("a", "acknowledged", 6)), 0, answer = true) // the ack's answer, saved after the replay
        assertEquals(listOf("stew seen"), store.rows["a"]!!.markLines)
    }

    @Test fun aStoppedClientsResetDoesNotUndoTheNewClient() { // a restart while the open list was on its way
        val asked = java.util.concurrent.CountDownLatch(1)
        val gate = java.util.concurrent.CountDownLatch(1)
        open = { asked.countDown(); gate.await(5, java.util.concurrent.TimeUnit.SECONDS); """{"notifications":[${notifJson("a", "active", 3)}],"seq":3}""" }
        onConnect = { n, ws -> if (n == 1) ws.send("""{"type":"reset"}""") }
        val exec = java.util.concurrent.Executors.newSingleThreadScheduledExecutor()
        start(replayQuietMs = 50, exec = exec)
        assertTrue(asked.await(30, java.util.concurrent.TimeUnit.SECONDS))
        client!!.stop()
        store.apply(listOf(notif("a", "dismissed", 9)), 9) // the new client: cleared on another device
        gate.countDown()
        assertTrue(exec.awaitTermination(30, java.util.concurrent.TimeUnit.SECONDS))
        assertEquals("dismissed", store.rows["a"]!!.state)
        assertEquals(9L, store.lastSeq())
    }

    @Test fun stopDiscardsScheduledReplayAndRetryWork() {
        val exec = java.util.concurrent.Executors.newSingleThreadScheduledExecutor()
        onConnect = { _, ws -> ws.send(ev(1, "waiting", "active")) }
        start(replayQuietMs = 3_600_000, exec = exec)
        await { serverSockets.isNotEmpty() }
        client!!.stop()
        assertTrue(exec.awaitTermination(2, java.util.concurrent.TimeUnit.SECONDS))
    }

    @Test fun invalidApprovalPromptIsRetried() {
        store.queue += Pending(1, "asked-invalid", "reply", """{"reply":"yes","seq":4}""")
        current = { notifJson(it, "active", 4) }
        start()
        await { store.queue.isEmpty() }
        assertEquals(2, posts.size)
        assertEquals(listOf("confirm"), store.outcomes)
    }

    @Test fun replayIsCoalescedAndSeqSaved() {
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(ev(1, "a", "active"))
                ws.send(ev(2, "a", "dismissed")) // cleared on another phone while we were offline
                ws.send(ev(3, "b", "active"))
                ws.send("""{"type":"ready","seq":3}""")
            }
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(listOf("0"), wsSince)
        assertEquals(1, store.applies.size) // one batch, so the phone never buzzed for "a"
        assertEquals("dismissed", store.rows["a"]!!.state)
        assertEquals("active", store.rows["b"]!!.state)
        assertEquals(3L, store.lastSeq())
    }

    @Test fun readySeqMovesCursorWithNoVisibleEvents() {
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":900}""") }
        start()
        await { store.lastSeq() == 900L }
    }

    @Test fun settingsMessageReachesTheApp() {
        onConnect = { _, ws ->
            ws.send("""{"type":"settings","settings":{"snooze_intervals":["15m","2h"],"snooze_default":"2h"}}""")
            ws.send("""{"type":"ready","seq":0}""")
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(Snooze("2h", listOf("15m", "2h")), Snooze.from(org.json.JSONObject(settings.single())))
    }

    /** #764: a phone that begins following its topic choices reloads, so cards of a topic it no longer shows leave. */
    @Test fun followingASetReloadsWhatThePhoneHolds() {
        store.rows["hidden"] = notif("hidden", "active", 1)
        open = { """{"notifications":[${notifJson("shown", "active", 9)}],"seq":9}""" }
        onConnect = { n, ws ->
            if (n == 1) ws.send("""{"type":"settings","settings":{"subscriptions":{"filtered":true,"topics":{"t":false}}}}""")
            ws.send("""{"type":"ready","seq":9}""")
        }
        start()
        await { wsSince.size >= 2 }
        assertEquals(setOf("shown"), store.rows.keys)
        assertTrue(lists.single(), lists.single().contains("subscribed=mine"))
        assertTrue(wsPaths.all { "subscribed=mine" in it })
    }

    @Test fun liveEventAfterReadyIsAppliedAtOnce() {
        onConnect = { _, ws ->
            ws.send("""{"type":"ready","seq":0}""")
            ws.send(ev(9, "x", "resolved"))
        }
        start()
        await { store.rows["x"]?.state == "resolved" }
        assertEquals(9L, store.lastSeq())
    }

    @Test fun onlyLiveEventsMayMoveACard() { // #598: a replay is a catch-up, it never animates
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(ev(1, "old", "active"))
                ws.send("""{"type":"ready","seq":1}""")
                ws.send(ev(2, "new", "active"))
                ws.send(ev(3, "new", "dismissed"))
                ws.send(ev(4, "new", "active").replace("\"created\"", "\"repeat\""))
                ws.send(ev(5, "z", "active").replace("\"created\"", "\"state\"").replace("\"seq\":5,", "\"seq\":5,\"via\":\"snooze_end\","))
            }
        }
        start()
        await { store.lastSeq() == 5L }
        assertEquals(listOf("new:true", "new:false", "new:true", "z:true"), store.lives.toList())
    }

    @Test fun aRepeatEventAlertsAgain() {
        onConnect = { _, ws ->
            ws.send("""{"type":"ready","seq":0}""")
            ws.send(ev(4, "r", "active"))
            ws.send(ev(5, "r", "active").replace("\"created\"", "\"repeat\""))
        }
        start()
        await { store.rows["r"]?.seq == 5L }
        assertEquals(listOf(false, true), store.again.toList()) // only the repeat rings while it is showing
    }

    @Test fun aWatchCheckUpdatesTheCardQuietly() {
        val checked = "2026-11-19T10:01:00Z"
        onConnect = { _, ws ->
            ws.send("""{"type":"ready","seq":0}""")
            ws.send(ev(1, "watch", "active"))
            ws.send(ev(2, "watch", "active")
                .replace("\"type\":\"created\"", "\"type\":\"updated\",\"via\":\"watch_check\"")
                .replace("\"message\":\"m\"", "\"message\":\"BTC 101000\",\"checked_at\":\"$checked\""))
        }
        start()
        await { store.lastSeq() == 2L }
        assertEquals(listOf("watch:true", "watch:false"), store.lives.toList())
        assertTrue(store.quiet.last())
        assertTrue(store.alerts.last().isEmpty())
        assertEquals("BTC 101000", store.rows["watch"]!!.message)
        assertEquals(java.time.Instant.parse(checked).toEpochMilli(), store.rows["watch"]!!.checkedAt)
    }

    @Test fun aReplayedWatchCheckKeepsTheOriginalAlertDecision() {
        val changed = java.time.Instant.now().toString()
        fun update(seq: Long, id: String) = ev(seq, id, "active")
            .replace("\"type\":\"created\"", "\"type\":\"updated\",\"via\":\"watch_check\"")
            .replace("\"message\":\"m\"", "\"message\":\"new price\"")
        onConnect = { _, ws ->
            ws.send(update(1, "old"))
            ws.send(ev(2, "new", "active").replace("2026-11-19T10:00:00Z", changed))
            ws.send(update(3, "new"))
            ws.send("""{"type":"ready","seq":3}""")
        }
        start()
        await { store.lastSeq() == 3L }
        assertEquals(listOf(true, false), store.quiet.toList())
        assertEquals(listOf(emptySet<String>(), setOf("new")), store.alerts.toList())
        assertEquals("new price", store.rows["old"]!!.message)
        assertEquals("new price", store.rows["new"]!!.message)
    }

    @Test fun readyTellsThePhoneWhichMarksAreItsOwn() { // #451: never guessed, and an older server sends none
        onConnect = { n, ws -> ws.send(if (n == 1) """{"type":"ready","seq":1,"mark_id":"u1"}""" else """{"type":"ready","seq":1}""") }
        start()
        await { store.markIds.isNotEmpty() }
        assertEquals(listOf("u1"), store.markIds.toList())
        val n = Notif.fromJson(org.json.JSONObject(notifJson("m", "active", 1)).put("marks", org.json.JSONArray(
            """[{"by":"stew","by_id":"t9","mark":"seen"},{"by":"justin","by_id":"u1","mark":"actioned","note":"done"}]""")))
        assertEquals("done", n.markBy("u1")!!.optString("note"))
        assertEquals(null, n.markBy("u2"))
        assertEquals(null, n.markBy("")) // no id from the server: no own mark, so no Remove
    }

    @Test fun aMarkUpdatesTheCardQuietly() { // card marks: someone else saw or actioned it, nothing rings
        val mark = """"marks":[{"by":"stew","mark":"actioned","note":"filed relay#512"}],"seq":6}"""
        onConnect = { _, ws ->
            ws.send(ev(5, "z", "active").replace("\"created\"", "\"mark\"").replace("\"seq\":5}}", "$mark}")) // only a mark in the replay
            ws.send("""{"type":"ready","seq":6}""")
            ws.send(ev(7, "y", "active"))
            ws.send(ev(8, "y", "active").replace("\"created\"", "\"mark\"").replace("\"seq\":8}}", mark.replace(":6", ":8") + "}"))
        }
        start()
        await { store.lastSeq() == 8L } // set after the row, so the row is there too
        assertEquals(listOf("stew actioned: filed relay#512"), store.rows["z"]!!.markLines)
        assertEquals(listOf("stew actioned: filed relay#512"), store.rows["y"]!!.markLines)
        assertEquals(listOf(true, false, false, true), store.quiet.toList()) // mark z, the empty replay save, y created, mark y
        assertEquals(8L, store.lastSeq())
    }

    @Test fun aReplayedMarkKeepsTheAlertsSilence() { // the mark event has no silenced field, the created one does
        val mark = """"marks":[{"by":"stew","mark":"seen"}],"seq":6}"""
        onConnect = { _, ws ->
            ws.send(ev(5, "x", "active").replace("\"seq\":5}}", "\"silenced\":true,\"seq\":5}}"))
            ws.send(ev(6, "x", "active").replace("\"created\"", "\"mark\"").replace("\"seq\":6}}", "$mark}"))
            ws.send("""{"type":"ready","seq":6}""")
        }
        start()
        await { store.lastSeq() == 6L }
        assertTrue(store.rows["x"]!!.silenced)
        assertEquals(listOf("stew seen"), store.rows["x"]!!.markLines)
    }

    @Test fun aReplayedMarkIsDroppedOnANewEpoch() {
        store.epoch = "old"
        open = { """{"notifications":[${notifJson("fresh", "active", 2)}],"seq":3,"epoch":"new"}""" }
        onConnect = { n, ws ->
            if (n == 1) ws.send(ev(91, "other", "active").replace("\"created\"", "\"mark\""))
            ws.send("""{"type":"ready","seq":${if (n == 1) 91 else 3},"epoch":"new"}""")
        }
        start()
        await { wsSince.size >= 2 }
        assertEquals(setOf("fresh"), store.rows.keys)
        assertTrue(store.applies.none { c -> c.any { it.id == "other" } }) // the other database's mark is never saved, not even briefly
    }

    @Test fun reconnectAsksForEventsSinceLastSeq() {
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(ev(4, "a", "active"))
                ws.send("""{"type":"ready","seq":4}""")
                ws.close(1001, "server restart")
            }
        }
        start()
        await { wsSince.size >= 2 }
        assertEquals("4", wsSince[1])
    }

    @Test fun resetReplacesEverythingWithOpenList() {
        store.rows["stale"] = notif("stale", "active", 1)
        // A full first page (500) means the client must ask for the next one with before=<last id>.
        val page1 = (1..Api.PAGE).joinToString(",") { notifJson("p$it", "active", 40) }
        open = { before ->
            if (before == null) """{"notifications":[$page1],"seq":50}"""
            else """{"notifications":[${notifJson("last", "active", 41)}],"seq":51}"""
        }
        onConnect = { n, ws -> if (n == 1) ws.send("""{"type":"reset"}""") else ws.send("""{"type":"ready","seq":50}""") }
        start()
        await { wsSince.size >= 2 }
        assertEquals(Api.PAGE + 1, store.rows.size)
        assertTrue(!store.rows.containsKey("stale") && store.rows.containsKey("last"))
        assertEquals(2, lists.size)
        assertTrue(lists[1], lists[1].contains("before=p${Api.PAGE}&"))
        assertEquals("50", wsSince[1]) // seq from the first page, read by the server before its query
    }

    /** #588: a list row silenced for this device stays silenced after a reset, so the tray shows it without an alert. */
    @Test fun aResetKeepsTheListsSilence() {
        open = { """{"notifications":[${notifJson("q", "active", 4).replace("\"seq\":4", "\"silenced\":true,\"seq\":4")},${notifJson("loud", "active", 5)}],"seq":5}""" }
        onConnect = { n, ws -> if (n == 1) ws.send("""{"type":"reset"}""") else ws.send("""{"type":"ready","seq":5}""") }
        start()
        await { wsSince.size >= 2 }
        assertTrue(store.rows["q"]!!.silenced)
        assertTrue(!store.rows["loud"]!!.silenced)
    }

    @Test fun aNewEpochIsHandledLikeAReset() {
        store.epoch = "old"
        store.apply(listOf(notif("stale", "active", 90)), 90) // a cursor from the old database
        open = { """{"notifications":[${notifJson("fresh", "active", 2)}],"seq":3,"epoch":"new"}""" }
        // The new database happens to have events past our cursor, so the server sees nothing wrong and replays.
        onConnect = { n, ws ->
            if (n == 1) ws.send(ev(91, "other", "active"))
            ws.send("""{"type":"ready","seq":${if (n == 1) 91 else 3},"epoch":"new"}""")
        }
        start()
        await { wsSince.size >= 2 }
        assertEquals(listOf("90", "3"), wsSince.take(2))
        assertEquals(setOf("fresh"), store.rows.keys) // neither the stale row nor the replayed one
        assertEquals("new", store.epoch)
        assertEquals(1, lists.size)
    }

    @Test fun theFirstEpochSeenIsSavedWithoutAReset() {
        store.apply(listOf(notif("a", "active", 4)), 4)
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":4,"epoch":"e1"}""") }
        start()
        await { store.epoch == "e1" }
        assertTrue(lists.isEmpty() && store.rows.containsKey("a"))
    }

    @Test fun queuedActionsGoOutInOrderOnConnectAndA404IsDropped() {
        store.queue += Pending(1, "a", "dismiss")
        store.queue += Pending(2, "gone", "ack")
        answer = { if (it.endsWith("/a/dismiss")) notifJson("a", "dismissed", 5) else "{}" }
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { store.queue.isEmpty() && SyncClient.Status.CONNECTED in statuses }
        assertEquals(listOf("/api/v1/notifications/a/dismiss", "/api/v1/notifications/gone/ack"), posts)
        assertEquals(listOf("a"), store.applies.zip(store.answers).filter { it.second }.flatMap { p -> p.first.map { it.id } }) // the taken Clear (#550)
    }

    @Test fun aRefusedActionTakesTheServersRow() {
        store.rows["stale"] = notif("stale", "acknowledged", 4) // the tap's local guess
        store.queue += Pending(1, "stale", "reply", """{"reply":"yes","seq":4}""")
        current = { if (it == "stale") notifJson("stale", "active", 5) else null } // the question changed since
        getFails = 1 // the first fetch fails: the action stays queued and is tried again
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { store.queue.isEmpty() && SyncClient.Status.CONNECTED in statuses }
        assertEquals(List(2) { "/api/v1/notifications/stale" }, gets)
        assertEquals("active", store.rows["stale"]!!.state)
    }

    @Test fun aRefusedApprovalSaysWhyAndIsNotRetried() { // #330: a 403 on a reply is about the tap, not the token
        store.rows["denied"] = notif("denied", "acknowledged", 4)
        store.queue += Pending(1, "denied", "reply", """{"reply":"yes","seq":4}""")
        current = { notifJson(it, "active", 4) }
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(listOf("approve_denied"), store.outcomes)
        assertEquals("active", store.rows["denied"]!!.state)
        assertEquals(listOf(true), store.quiet)
        assertEquals(listOf(false), store.answers) // refused: the row is not this phone's change (#550)
    }

    /** A 403 on a Clear means this token may not clear, not that sign-in failed: it is dropped, the card comes back and the queue moves on. */
    @Test fun aClearThisTokenMayNotMakeIsDroppedAndTold() {
        store.rows["noact"] = notif("noact", "dismissed", 4)
        store.rows["next"] = notif("next", "active", 4)
        store.queue += Pending(1, "noact", "dismiss", """{"seq":4}""")
        store.queue += Pending(2, "next", "ack", """{"seq":4}""")
        current = { notifJson(it, "active", 4) }
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(listOf("forbidden"), store.outcomes)
        assertEquals("active", store.rows["noact"]!!.state)
        assertTrue(posts.any { it.contains("next") })
    }

    /** The card cannot be read back either: the refused Clear is still dropped, so the queue behind it moves on. */
    @Test fun aRefusedClearWhoseCardCannotBeReadIsStillDropped() {
        store.rows["noact-noread"] = notif("noact-noread", "dismissed", 4)
        store.queue += Pending(1, "noact-noread", "dismiss", """{"seq":4}""")
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(listOf("forbidden"), store.outcomes)
    }

    @Test fun aRefusedTypedAnswerSaysWhyQuietly() { // #153: a 400 is about the text, so it says so and never rings
        store.rows["badtext"] = notif("badtext", "acknowledged", 4)
        store.queue += Pending(1, "badtext", "reply", """{"reply":"other","text":"x","seq":4}""")
        current = { notifJson(it, "active", 4) }
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(listOf("bad_request"), store.outcomes)
        assertEquals("active", store.rows["badtext"]!!.state)
        assertEquals(listOf(true), store.quiet)
    }

    @Test fun aRefusedTapRetriedAfterAFailedRefetchSaysWhyOnce() { // #345
        store.rows["denied"] = notif("denied", "acknowledged", 4)
        store.queue += Pending(1, "denied", "reply", """{"reply":"yes","seq":4}""")
        current = { notifJson(it, "active", 4) }
        getFails = 1 // the refetch after the refusal fails once, so the tap stays queued and is sent again
        val api = Api(http, server.url("/").toString().trimEnd('/'), "tok")
        assertTrue(runCatching { flushPending(store, api) }.isFailure)
        assertEquals(1, store.queue.size)
        flushPending(store, api)
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(listOf("approve_denied"), store.outcomes)
    }

    @Test fun aTapAlreadyToldBeforeARestartStaysQuiet() { // #383: the flag comes from the saved row, not this process
        store.rows["denied"] = notif("denied", "acknowledged", 4)
        store.queue += Pending(1, "denied", "reply", """{"reply":"yes","seq":4}""", told = true)
        current = { notifJson(it, "active", 4) }
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(emptyList<Pending>(), store.queue)
        assertEquals(emptyList<String>(), store.outcomes)
    }

    @Test fun aDevicesMessageTellsTheApp() { // #345: Settings reloads the device list when one connects or drops
        onConnect = { _, ws ->
            ws.send("""{"type":"devices","devices":[]}""")
            ws.send("""{"type":"ready","seq":0}""")
        }
        start()
        await { devices == 2 } // once for the message, once on ready (changes made while offline)
    }

    @Test fun aReconnectedDeviceEventReloadsTheListAndKeepsTheStream() { // #1012: a signed-out row taken back
        onConnect = { _, ws ->
            ws.send("""{"type":"ready","seq":0}""")
            ws.send("""{"seq":1,"type":"device","action":"reconnected","id":"dev_1"}""")
        }
        start()
        await { devices == 2 } // once on ready, once for the event
        assertEquals(SyncClient.Status.CONNECTED, statuses.last())
    }

    @Test fun anAskAnswerShowsThePromptAndKeepsTheQuestionOpen() { // #330: 202 with the confirm prompt
        store.rows["asked"] = notif("asked", "acknowledged", 4) // the tap's local guess
        store.queue += Pending(1, "asked", "reply", """{"reply":"yes","seq":4}""")
        current = { notifJson(it, "active", 4) }
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(listOf("confirm"), store.outcomes)
        assertEquals("active", store.rows["asked"]!!.state)
        assertEquals("active", store.rows["prompt"]!!.state)
        assertEquals(listOf(false, false), store.answers) // the question did not change, so a repeat behind it may still ring (#550)
        assertEquals(listOf("/api/v1/notifications/asked"), gets)
    }

    @Test fun aHungSendDoesNotHoldBackEvents() {
        store.queue += Pending(1, "slow", "dismiss")
        onConnect = { _, ws ->
            ws.send("""{"type":"ready","seq":0}""")
            ws.send(ev(7, "x", "dismissed")) // cleared on another device
        }
        start()
        await { store.rows["x"] != null }
        assertTrue("the event waited for the send", !slowAnswered)
        release.countDown()
        await { store.queue.isEmpty() }
    }

    @Test fun theAnswerToASendBeatsAnOlderEvent() {
        store.rows["a"] = notif("a", "active", 1)
        answer = { if (it.endsWith("/a/dismiss")) notifJson("a", "dismissed", 5) else "{}" }
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":2}""") }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        store.queue += Pending(1, "a", "dismiss")
        client!!.flushSoon()
        await { store.queue.isEmpty() }
        serverSockets.last().send(ev(3, "a", "active")) // the server's event from before the dismiss, delivered late
        serverSockets.last().send(ev(4, "y", "active"))
        await { store.rows["y"] != null }
        assertEquals("dismissed", store.rows["a"]!!.state)
        assertEquals(4L, store.lastSeq()) // the answer did not move the cursor
    }

    @Test fun failedSendWhileConnectedRetriesOnItsOwn() {
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        store.queue += Pending(1, "flaky", "dismiss")
        client!!.flushSoon() // first POST gets 503 while the socket stays up
        await { store.queue.isEmpty() }
        assertEquals(2, posts.size)
        assertEquals(1, wsSince.size) // no reconnect was needed
    }

    @Test fun stopDuringASendSendsNothingMore() {
        store.queue += Pending(1, "slow", "dismiss")
        store.queue += Pending(2, "b", "snooze")
        start()
        await { posts.isNotEmpty() } // the first send is held open by the server
        client!!.stop() // a restart: the next client sends "b" itself, so this one must not send it again
        release.countDown()
        Thread.sleep(500)
        assertEquals(listOf("/api/v1/notifications/slow/dismiss"), posts)
    }

    @Test fun badTokenStopsRetrying() {
        wsResponse = { MockResponse().setResponseCode(401) }
        start()
        await { SyncClient.Status.AUTH_FAILED in statuses }
        Thread.sleep(300) // 15 backoff periods at 20 ms
        assertEquals(1, wsSince.size)
    }

    @Test fun unlinkedFromAnotherDeviceSignsOutAtOnce() {
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send("""{"type":"ready","seq":0}""")
                ws.close(1013, "token revoked") // what the server sends when this phone is unlinked or its token revoked
            }
        }
        start()
        await { SyncClient.Status.AUTH_FAILED in statuses }
        Thread.sleep(300) // 15 backoff periods at 20 ms
        assertEquals(1, wsSince.size) // no retry with a token the server already refused
    }

    @Test fun serverDownRetriesWithBackoff() {
        wsResponse = { MockResponse().setResponseCode(503) }
        start()
        await { wsSince.size >= 3 }
        assertTrue(SyncClient.Status.OFFLINE in statuses)
    }

    @Test fun busyServerIsLeftAloneForItsRetryAfter() {
        wsResponse = { if (wsSince.size == 1) MockResponse().setResponseCode(429).setHeader("Retry-After", "1") else null }
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { SyncClient.Status.BUSY in statuses }
        client!!.kick(force = true) // a network switch does not cut the wait short either
        await { SyncClient.Status.CONNECTED in statuses }
        // Measured, not slept: the 20 ms backoff alone would have retried within a few ms.
        assertTrue("retried too soon", wsAt[1] - wsAt[0] >= 1_000_000_000L)
    }

    @Test fun busySendWaitsForRetryAfter() {
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        store.queue += Pending(1, "busy", "dismiss")
        client!!.flushSoon()
        await { posts.isNotEmpty() }
        store.queue += Pending(2, "b", "dismiss")
        client!!.flushSoon() // a new tap does not cut the wait short either
        await { store.queue.isEmpty() }
        assertTrue("sent again too soon", postAt[1] - postAt[0] >= 1_000_000_000L) // flushRetryMs is 50
        // The retry finds two dismisses queued and sends them as one clear (#108).
        assertEquals(listOf("/api/v1/notifications/busy/dismiss", "/api/v1/notifications/clear"), posts)
    }

    @Test fun theAnswerToOurOwnTapIsSavedQuietly() {
        answer = { notifJson("a", "active", 5) } // reopened from the inbox
        current = { notifJson(it, "active", 6) } // a row that changed since the tap
        store.queue += Pending(1, "a", "reopen")
        store.queue += Pending(2, "stale", "dismiss")
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(listOf(true, false), store.quiet)
    }

    @Test fun aSwipedStackGoesOutAsOneClear() {
        store.queue += Pending(1, "a", "dismiss")
        store.queue += Pending(2, "b", "dismiss")
        store.queue += Pending(3, "a", "reopen") // after the run: still its own call, after the clear
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(listOf("/api/v1/notifications/clear", "/api/v1/notifications/a/reopen"), posts)
        val clear = server.takeRequest()
        assertEquals("""{"ids":["a","b"]}""", clear.body.readUtf8())
        assertTrue(store.queue.isEmpty())
    }

    @Test fun anAckQueuedFirstDoesNotSplitAClear() { // #425
        store.queue += Pending(1, "a", "ack")
        store.queue += Pending(2, "b", "dismiss")
        store.queue += Pending(3, "c", "dismiss")
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(listOf("/api/v1/notifications/a/ack", "/api/v1/notifications/clear"), posts)
        assertTrue(store.queue.isEmpty())
    }

    @Test fun aClearRunKeepsOneVia() { // #267: each clear call is logged the way it was made
        store.queue += Pending(1, "a", "dismiss", """{"via":"tray_button"}""")
        store.queue += Pending(2, "b", "dismiss", """{"via":"tray_button"}""")
        store.queue += Pending(3, "c", "dismiss", """{"via":"app"}""") // another gesture: its own call
        flushPending(store, Api(http, server.url("/").toString().trimEnd('/'), "tok"))
        assertEquals(listOf("/api/v1/notifications/clear", "/api/v1/notifications/c/dismiss"), posts)
        assertEquals("""{"ids":["a","b"],"via":"tray_button"}""", server.takeRequest().body.readUtf8())
        assertEquals("""{"via":"app"}""", server.takeRequest().body.readUtf8())
    }

    @Test fun aFailedReplaySaveIsRetriedFromTheSameCursor() {
        store.failOnce = true
        onConnect = { _, ws ->
            ws.send(ev(1, "a", "active"))
            ws.send("""{"type":"ready","seq":1}""")
        }
        start()
        await { store.rows["a"] != null }
        assertEquals(listOf("0", "0"), wsSince)
    }

    @Test fun aShowAfterAHideInTheReplayIsAFreshAlert() { // #589
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(ev(1, "w", "active"))
                ws.send(ev(2, "w", "snoozed"))
                ws.send(ev(3, "w", "active")) // the snooze ended while we were offline
                ws.send(ev(4, "w", "active").replace("\"created\"", "\"repeat\"")) // carries the show forward
                ws.send(ev(5, "o", "dismissed"))
                ws.send(ev(6, "o", "active")) // reopened elsewhere
                ws.send(ev(7, "p", "active"))
                ws.send(ev(8, "p", "active").replace("\"created\"", "\"repeat\"")) // a repeat alone never makes a show
                ws.send(ev(9, "h", "active"))
                ws.send(ev(10, "h", "resolved")) // hidden at the end: nothing to ring
                ws.send(ev(11, "u", "dismissed"))
                ws.send(ev(12, "u", "active")) // this phone's own Undo, say
                ws.send(ev(13, "u", "active").replace("\"created\"", "\"updated\"")) // then an edit: still the show at 12
                ws.send("""{"type":"ready","seq":13}""")
            }
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(listOf(mapOf("w" to 3L, "o" to 6L, "u" to 12L)), store.shown.toList())
        assertEquals(listOf(false), store.quiet.toList())
    }

    @Test fun aRecentAlertMissedOfflineIsStillANewAlert() { // #1067: so a priority 5 one may still open the full-screen alert
        val now = java.time.Instant.now()
        fun at(e: String, t: java.time.Instant) = e.replace("2026-11-19T10:00:00Z", t.toString())
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send(at(ev(1, "new", "active"), now.minusSeconds(30)))
                ws.send(at(ev(2, "old", "active"), now.minusSeconds(FRESH_ALERT_MS / 1000 + 60))) // long past: only the tray entry
                ws.send(at(ev(3, "back", "active").replace("\"created\"", "\"state\""), now)) // reopened: not a new alert
                ws.send("""{"type":"ready","seq":3}""")
            }
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(listOf(setOf("new")), store.alerts.toList())
    }

    @Test fun aStandaloneSendRequiresTheSameDatabase() {
        store.epoch = "original"
        store.queue += Pending(1, "a", "dismiss")
        val api = Api(http, server.url("/").toString(), "tok")
        open = { """{"notifications":[],"seq":0,"epoch":"replacement"}""" }
        assertTrue(runCatching { flushPending(store, api) }.exceptionOrNull() is java.io.IOException)
        assertTrue(posts.isEmpty())
        assertEquals(1, store.queue.size)

        open = { """{"notifications":[],"seq":0,"epoch":"original"}""" }
        flushPending(store, api)
        assertEquals(listOf("/api/v1/notifications/a/dismiss"), posts)
        assertTrue(store.queue.isEmpty())
    }

    @Test fun anUnverifiedDatabaseCannotReceiveOldPendingActions() {
        store.epoch = "original"
        store.queue += Pending(1, "a", "dismiss")
        start()
        await { serverSockets.isNotEmpty() }
        Thread.sleep(200)
        assertTrue(posts.isEmpty())
        serverSockets.last().send("""{"type":"ready","seq":0,"epoch":"original"}""")
        await { store.queue.isEmpty() }
        assertEquals(listOf("/api/v1/notifications/a/dismiss"), posts)
    }

    @Test fun aFullReplayBufferFromAnotherDatabaseUsesTheOpenListWithoutSavingItsRows() {
        store.epoch = "original"
        open = { """{"notifications":[${notifJson("fresh", "active", 501)}],"seq":501,"epoch":"replacement"}""" }
        onConnect = { n, ws ->
            if (n == 1) {
                (1..500L).forEach { ws.send(ev(it, "r$it", "active")) }
            }
            ws.send("""{"type":"ready","seq":501,"epoch":"replacement"}""")
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(2, lists.size) // the epoch probe, then the open list
        assertTrue(store.applies.flatten().none { it.id.startsWith("r") })
        assertEquals(setOf("fresh"), store.rows.keys)
    }

    @Test fun aFullReplayBufferFromOurDatabaseIsSavedQuietlyAndKeepsHistory() {
        store.epoch = "same"
        store.rows["old"] = Notif.fromJson(org.json.JSONObject(notifJson("old", "dismissed", 1)))
        open = { """{"notifications":[],"seq":1,"epoch":"same"}""" }
        onConnect = { n, ws ->
            if (n == 1) (2..501L).forEach { ws.send(ev(it, "r$it", "active")) }
            ws.send("""{"type":"ready","seq":501,"epoch":"same"}""")
        }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(1, lists.size) // the epoch probe only: no reset
        assertEquals(1, serverSockets.size)
        assertEquals(Notif.DISMISSED, store.rows["old"]?.state)
        assertEquals(500, store.rows.keys.count { it.startsWith("r") })
        assertTrue(store.quiet.all { it })
    }

    @Test fun aSlowReplayStaysQuietAndDoesNotSaveBeforeReady() {
        onConnect = { n, ws -> if (n == 1) {
            ws.send(ev(1, "a", "snoozed"))
            ws.send(ev(2, "a", "active"))
        } }
        start(replayQuietMs = 100)
        await { serverSockets.isNotEmpty() }
        Thread.sleep(300)
        assertTrue(store.applies.isEmpty())
        assertTrue("$statuses", SyncClient.Status.CONNECTED !in statuses)
        serverSockets.last().send("""{"type":"ready","seq":2}""")
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals(Notif.ACTIVE, store.rows["a"]?.state)
        assertEquals(listOf(true), store.quiet)
        assertEquals(emptyMap<String, Long>(), store.shown.single())
    }

    @Test fun aReplayDroppedBeforeASaveDoesNotMoveTheCursor() {
        // Socket 1 replays 11..20, then drops with no `ready`. The close arrives after the events on the
        // same socket, so they are in the buffer when it drops; no timer race (#75). The quiet save is off.
        onConnect = { n, ws ->
            if (n == 1) { (11..20L).forEach { ws.send(ev(it, "r$it", "active")) }; ws.close(1001, "dropped") }
            else ws.send("""{"type":"ready","seq":0}""") // the new socket has nothing to replay
        }
        start(replayQuietMs = 600_000)
        await { SyncClient.Status.CONNECTED in statuses }
        assertEquals("0", wsSince[1])
        assertEquals(0L, store.lastSeq()) // events 11..20 must still be replayed
    }

    @Test fun anUnreadableEventReconnectsFromTheSameCursor() {
        onConnect = { n, ws ->
            if (n == 1) {
                ws.send("""{"type":"ready","seq":1}""")
                ws.send("""{"seq":2,"type":"created","notification":{}}""") // no id
                ws.send(ev(3, "c", "active")) // must not move the cursor past seq 2
            } else ws.send("""{"type":"ready","seq":3}""")
        }
        start()
        await { wsSince.size >= 2 }
        assertEquals("1", wsSince[1])
    }

    @Test fun anUnreadableOpenListIsRetried() {
        var calls = 0
        open = { if (++calls == 1) "not json" else """{"notifications":[],"seq":7}""" }
        onConnect = { n, ws -> if (n <= 2) ws.send("""{"type":"reset"}""") else ws.send("""{"type":"ready","seq":7}""") }
        start()
        await { store.lastSeq() == 7L && SyncClient.Status.CONNECTED in statuses }
        assertEquals(2, lists.size)
    }

    @Test fun aNetworkSwitchReconnectsALiveSocket() {
        onConnect = { _, ws -> ws.send("""{"type":"ready","seq":0}""") }
        start()
        await { SyncClient.Status.CONNECTED in statuses }
        client!!.kick() // the same network came back: keep the socket
        Thread.sleep(200)
        assertEquals(1, wsSince.size)
        client!!.kick(force = true)
        await { wsSince.size >= 2 }
    }

    private fun await(cond: () -> Boolean) {
        val end = System.currentTimeMillis() + 30_000 // a ceiling only: a loaded build box can be slow (#75)
        while (!cond()) {
            check(System.currentTimeMillis() < end) { "timed out; statuses=$statuses since=$wsSince rows=${store.rows.keys}" }
            Thread.sleep(10)
        }
    }

    private fun notifJson(id: String, state: String, seq: Long) =
        """{"id":"$id","topic":"t","title":"T","message":"m","priority":3,"tags":[],"actions":[],"state":"$state",
           "created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-19T10:00:00Z","seq":$seq}"""

    private fun ev(seq: Long, id: String, state: String) =
        """{"seq":$seq,"type":"${if (state == "active") "created" else "state"}","notification":${notifJson(id, state, seq)}}"""

    private fun notif(id: String, state: String, seq: Long) = Notif.fromJson(org.json.JSONObject(notifJson(id, state, seq)))

    /** Mirrors RoomStore rules: keep a row only if its seq is not older than what we have. */
    class FakeStore : Store {
        val rows = java.util.concurrent.ConcurrentHashMap<String, Notif>()
        val queue = CopyOnWriteArrayList<Pending>()
        val applies = CopyOnWriteArrayList<Collection<Notif>>()
        val quiet = CopyOnWriteArrayList<Boolean>()
        @Volatile var failOnce = false
        @Volatile private var seq = 0L

        override fun lastSeq() = seq
        val lives = CopyOnWriteArrayList<String>()
        override fun live(notifs: Collection<Notif>, arrive: Boolean) { notifs.forEach { lives += "${it.id}:$arrive" } }
        val again = CopyOnWriteArrayList<Boolean>()
        val answers = CopyOnWriteArrayList<Boolean>()
        val shown = CopyOnWriteArrayList<Map<String, Long>>()
        val alerts = CopyOnWriteArrayList<Set<String>>()
        @Synchronized override fun apply(notifs: Collection<Notif>, seq: Long, quiet: Boolean, again: Boolean, answer: Boolean, shown: Map<String, Long>, alerts: Set<String>) {
            if (failOnce) { failOnce = false; throw IllegalStateException("disk full") }
            applies += notifs
            this.shown += shown
            this.alerts += alerts
            this.quiet += quiet
            this.again += again
            answers += answer
            for (n in notifs) if (n.seq >= (rows[n.id]?.seq ?: 0)) rows[n.id] = n
            this.seq = maxOf(this.seq, seq)
        }
        override fun replaceAll(open: List<Notif>, seq: Long, epoch: String) {
            rows.clear()
            open.forEach { rows[it.id] = it }
            this.seq = seq
            if (epoch.isNotEmpty()) this.epoch = epoch
        }
        @Volatile var epoch = ""
        override fun epoch() = epoch
        override fun saveEpoch(epoch: String) { this.epoch = epoch }
        val markIds = CopyOnWriteArrayList<String>()
        override fun saveMarkId(id: String) { markIds += id }
        override fun pending() = queue.toList()
        override fun removePending(p: Pending) { queue.removeIf { it.key == p.key } }
        val outcomes = CopyOnWriteArrayList<String>()
        override fun replyOutcome(p: Pending, outcome: String) { outcomes += outcome; queue.replaceAll { if (it.key == p.key) it.copy(told = true) else it } }
    }
}
