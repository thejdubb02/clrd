package me.itsjustin.clrd

import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.app.NotificationCompat
import androidx.core.app.RemoteInput
import androidx.core.content.ContextCompat
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.atomic.AtomicBoolean

/** What the phone tray should do for one notification. Pure, so it is unit tested on the JVM. */
sealed interface TrayStep {
    /** [again]: a `repeat` event, so it alerts even while it is still showing. */
    data class Show(val n: Notif, val silent: Boolean, val again: Boolean = false, val liveAlert: Boolean = false) : TrayStep
    data class Cancel(val id: String) : TrayStep

    companion object {
        fun fullScreen(n: Notif, alerting: Boolean, topics: Set<String>, allowed: Boolean) =
            alerting && allowed && n.priority == 5 && n.state == Notif.ACTIVE && !n.silenced && n.topic in topics

        /**
         * active: show and alert. acknowledged: keep showing, quietly, with who acked it.
         * snoozed: hide (the server re-activates it later, which shows it again).
         * dismissed and ordinary resolves cancel. Retained recoveries show quietly until cleared.
         */
        fun plan(n: Notif, muted: Set<String>): TrayStep = when {
            n.topic in muted -> Cancel(n.id)
            n.state == Notif.ACTIVE -> Show(n, silent = false) // a silenced one still counts as an alert here, so a swiped one comes back; post() keeps it quiet
            n.state == Notif.ACKNOWLEDGED || n.retainedRecovery -> Show(n, silent = true)
            else -> Cancel(n.id)
        }
    }
}

/** One tray button: a sender link or reply (docs/SPEC.md section 2), or one of ours, by its [Tray] action. */
data class TrayButton(val label: String = "", val res: Int = 0, val url: String? = null, val action: String? = null, val reply: String? = null, val device: Int? = null, val text: Boolean = false) {
    companion object {
        val ACK = TrayButton(res = R.string.tray_ack, action = Tray.ACTION_ACK)
        val SNOOZE = TrayButton(res = R.string.tray_snooze, action = Tray.ACTION_SNOOZE)
        val CLEAR = TrayButton(res = R.string.tray_clear, action = Tray.ACTION_CLEAR) // not the delete intent's, so the log tells them apart

        /**
         * Android shows 3 buttons at most. The sender's replies come first (at most 3, until someone answers),
         * then up to 2 sender links (http and https only) or device actions (copy, HTTP and broadcast), then ours fill what is left in this order:
         * Ack (unless acked already), Clear, Snooze.
         * The app inbox also offers Clear. Pure, so it is unit tested on the JVM.
         */
        fun pick(n: Notif): List<TrayButton> {
            if (n.retainedRecovery) return listOf(CLEAR)
            val objs = objs(n)
            // An answer approves the whole text (#366), so a text the tray may cut answers in the app, where it shows in full.
            // A picture's tray style shows the text as a short summary only.
            val replies = if (fitsTray(n.message) && n.file?.isImage != true) replies(n) else emptyList()
            val links = objs.mapIndexedNotNull { i, o ->
                val url = o.optString("url")
                if (DeviceAction.isDevice(o)) return@mapIndexedNotNull deviceButton(o, i)
                // Web links only, and short: a huge URL would not fit through Binder and would crash the post.
                if (url.length > 2048 || (!url.startsWith("https://", true) && !url.startsWith("http://", true))) null
                // Android matches intent schemes case-sensitively, so HTTPS://x must become https://x
                else TrayButton(o.optString("label"), if (o.optString("label").isBlank()) R.string.tray_open else 0, url.substringBefore(':').lowercase() + url.substring(url.indexOf(':')))
            }.take(minOf(2, 3 - replies.size))
            val ours = listOfNotNull(ACK.takeIf { n.state != Notif.ACKNOWLEDGED }, CLEAR, SNOOZE).take(3 - replies.size - links.size)
            return replies + links + listOf(ACK, SNOOZE, CLEAR).filter { it in ours } // ours keep their usual order
        }

        private fun deviceButton(o: JSONObject, index: Int): TrayButton {
            val label = o.optString("label")
            val fallback = if (DeviceAction.copyValue(o) != null) R.string.copy else R.string.tray_open
            return TrayButton(label, if (label.isBlank()) fallback else 0, device = index)
        }

        fun copies(n: Notif): List<TrayButton> = if (n.isFinal) emptyList() else objs(n).mapIndexedNotNull { index, o ->
            DeviceAction.copyValue(o)?.let { deviceButton(o, index) }
        }

        /** The sender's answer buttons, at most 3, until someone answers. The app card shows them too. */
        fun replies(n: Notif): List<TrayButton> = if (n.reply.isNotEmpty()) emptyList() else objs(n).mapNotNull { o ->
            o.optString("reply").takeIf { it.isNotEmpty() }?.let { TrayButton(o.optString("label").ifBlank { it }, reply = it, text = o.optBoolean("text")) }
        }.take(3)

        /** A typed answer's body (#153): the text trimmed, 1 to 1000 characters (code points), or null when it cannot be sent. */
        fun typed(reply: String, text: String, seq: Long): String? {
            val t = text.trim { it.isWhitespace() || it.code == 0x85 } // as the server trims (Go unicode.IsSpace)
            if (t.isEmpty() || t.codePointCount(0, t.length) > 1000) return null
            return JSONObject().put("reply", reply).put("text", t).put("seq", seq).toString()
        }

        /** The sender's action objects; a device button's index points into this list. */
        fun objs(n: Notif): List<JSONObject> {
            val a = runCatching { JSONArray(n.actions) }.getOrNull() ?: JSONArray()
            return (0 until a.length()).mapNotNull { a.optJSONObject(it) }
        }

        // ponytail: a guess at what an expanded tray row shows on a small phone, not measured. Lower it if a phone cuts sooner.
        const val TRAY_CHARS = 400
        const val TRAY_LINES = 8
        fun fitsTray(text: String) = text.length <= TRAY_CHARS && text.count { it == '\n' } < TRAY_LINES
    }
}

/**
 * Posts and cancels one account's system notifications. tag = clrd notification id, int id is always 0.
 * Account 0 posts exactly as before #78, so entries from an older build keep working; account n tags its
 * entries "a<n>:<id>" and groups them "topic:<n>:<topic>" (a topic has no colon), so two servers never touch each other's.
 */
class Tray(private val ctx: Context, private val acct: Account) {
    private val nm = ctx.getSystemService(NotificationManager::class.java)
    private val tagPrefix = if (acct.id == 0) "" else "a${acct.id}:"
    private val group = if (acct.id == 0) GROUP else "$GROUP${acct.id}:"
    private fun tag(id: String) = tagPrefix + id

    /** An entry of this account: its prefix, and for account 0 none of another account's. */
    private fun owns(tag: String?, prefix: String) = tag != null && tag.startsWith(prefix) && (acct.id != 0 || !OTHER.containsMatchIn(tag))

    /**
     * Adds this account to a tap's data URI, which is what PendingIntents match on. None means account 0. And its sign-in
     * ([Account.configGen], none for 0), so a tap from before a new token at the same address is refused (#860).
     */
    private fun Uri.Builder.account() = apply {
        if (acct.id != 0) appendQueryParameter(QUERY_ACCOUNT, "${acct.id}")
        if (acct.configGen != 0) appendQueryParameter(QUERY_GEN, "${acct.configGen}")
    }

    /** An entry's subtext; with more than one server set up it names this one first (#78). */
    private fun sub(text: String) = if (App.of(ctx).servers.size > 1) ctx.getString(R.string.tray_server, acct.host, text) else text

    /**
     * Makes the channels for [sound] (see [Sounds]) and deletes the other sounds' channels. Posts go to the new ones.
     * True when this change took the Urgent channel's Do Not Disturb pass with it. Channels are the phone's, so
     * every server changes them under one lock, the [App] (#860), which [Account.saveSound] holds until its sound is saved.
     */
    fun createChannels(sound: String = acct.sound): Boolean = synchronized(App.of(ctx)) {
        val uri = Sounds.uri(ctx, sound)
        val audio = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION).setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build()
        val names = listOf(R.string.channel_p1, R.string.channel_p2, R.string.channel_p3, R.string.channel_p4, R.string.channel_p5)
        val importance = listOf(NotificationManager.IMPORTANCE_MIN, NotificationManager.IMPORTANCE_LOW, NotificationManager.IMPORTANCE_DEFAULT, NotificationManager.IMPORTANCE_HIGH, NotificationManager.IMPORTANCE_HIGH)
        // A channel the user blocked or turned down in system settings stays that way on the new sound.
        val ours = nm.notificationChannels.filter { Sounds.isOurs(it.id) }
        val lowest = ours.groupBy { it.id[1].digitToInt() }.mapValues { (_, cs) -> cs.minOf { it.importance } }
        val mine = (1..5).map { p ->
            NotificationChannel(Sounds.channel(p, sound), ctx.getString(names[p - 1]), minOf(importance[p - 1], lowest[p] ?: importance[p - 1]))
                .apply { if (Sounds.known(sound) != Sounds.DEFAULT) setSound(uri, audio) }
        }
        nm.createNotificationChannels(
            mine + listOf(
                // No badge: the always-on "in sync" notice must not put a dot on the app icon.
                NotificationChannel(SERVICE_CHANNEL, ctx.getString(R.string.channel_service), NotificationManager.IMPORTANCE_MIN)
                    .apply { setShowBadge(false) },
            ),
        )
        // Every other server's sound keeps its channels too (#78): the sound is a server setting.
        val keep = mine.map { it.id }.toSet() + App.of(ctx).accounts.filter { it.id != acct.id }.flatMap { a -> (1..5).map { Sounds.channel(it, a.sound) } }
        val gone = ours.map { it.id }.filter { it !in keep }.toSet()
        val noticeUp = nm.activeNotifications.any { it.id == DND_ID && it.tag == dndTag }
        // Cancelled by us first: Android's own cancel on channel delete can fire the delete intent, which reads as a swipe.
        nm.activeNotifications.filter { it.notification.channelId in gone }.forEach { nm.cancel(it.tag, it.id) }
        gone.forEach(nm::deleteNotificationChannel)
        // Android never lets an app change a channel's badge setting after creation, so the old channel is replaced.
        nm.deleteNotificationChannel("service")
        val oldUrgent = Sounds.channel(5, acct.sound)
        val newUrgent = Sounds.channel(5, sound)
        val had = ours.any {
            it.id[1] == '5' && (it.id in gone || (it.id == oldUrgent && oldUrgent != newUrgent)) && it.canBypassDnd()
        }
        // A notice still up went with its old channel above; it comes back on the new one while the pass is still off.
        return dndLost(sound, had) && (had || noticeUp)
    }

    /** The DND notice's tag: none for account 0, as before; its server's id for the others (#921). */
    private val dndTag get() = if (acct.id == 0) null else "dnd${acct.id}"

    /**
     * A sound change from the server or an agent took the Do Not Disturb pass (#380). The person is not in
     * Settings to see the note there, so the tray says it once; a tap opens the switch.
     */
    fun dndNotice(sound: String = acct.sound) {
        val open = Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
            .putExtra(Settings.EXTRA_APP_PACKAGE, ctx.packageName)
            .putExtra(Settings.EXTRA_CHANNEL_ID, Sounds.channel(5, sound))
        nm.notify(
            dndTag, DND_ID, // one per server (#921): another server's notice neither replaces nor clears it
            NotificationCompat.Builder(ctx, Sounds.channel(5, sound)) // the channel it is about: muted only if urgent ones are
                .setSmallIcon(R.drawable.ic_stat_clrd)
                .setContentTitle(ctx.getString(R.string.dnd_notice_title))
                .setContentText(ctx.getString(R.string.dnd_notice))
                .setStyle(NotificationCompat.BigTextStyle().bigText(ctx.getString(R.string.dnd_notice)))
                .setContentIntent(PendingIntent.getActivity(ctx, DND_ID or (acct.id shl 8), open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
                .build(), // no auto cancel: it stays until the pass is back (see [dndLost])
        )
    }

    /** True when a sound change dropped the Urgent channel's Do Not Disturb pass and the person has not set it again (#346). */
    fun dndLost(sound: String = acct.sound, replacedHadIt: Boolean = false): Boolean {
        // Settings and a sound change both read then write the flag; a stale false must not undo a fresh true.
        val (restored, lost) = synchronized(this) {
            // Per server (#860): another server's sync must not clear the note this one raised. Account 0's is the old phone-wide key.
            val prefs = acct.prefs
            val was = prefs.getBoolean("dnd_lost", false)
            val lost = Sounds.dndLost(was, replacedHadIt, nm.getNotificationChannel(Sounds.channel(5, sound))?.canBypassDnd() == true)
            prefs.edit().putBoolean("dnd_lost", lost).apply()
            if (was && !lost) nm.cancel(dndTag, DND_ID) // turned back on: the tray notice has done its job
            (was && !lost) to lost
        }
        if (restored) dropUntagged() // outside this lock: it takes the app's and other servers' (#951)
        return lost
    }

    /** Puts this server's notice up again if its pass is still lost and the notice is not showing (#951). */
    @Synchronized fun dndAgain() {
        if (acct.prefs.getBoolean("dnd_lost", false) && nm.activeNotifications.none { it.tag == dndTag && it.id == DND_ID }) dndNotice()
    }

    /**
     * Before #921 every server's notice had no tag, so the untagged one goes when this server's does, unless account 0
     * still has its own up (#943). Its owner is unknown, so each other server still without the pass then shows its own
     * tagged one (#951). Never called under this tray's lock: that order would deadlock against a sound change.
     */
    private fun dropUntagged() {
        val app = App.of(ctx)
        if (dndTag != null) {
            if (app.account.prefs.getBoolean("dnd_lost", false)) return
            nm.cancel(null, DND_ID)
        }
        app.accounts.filter { it.id != 0 && it.id != acct.id }.forEach { it.tray.dndAgain() }
    }

    /** True when the phone's own settings override the chosen sound (changed sound or importance on p3..p5). */
    fun soundOverridden(sound: String = acct.sound): Boolean =
        Sounds.overridden(
            Sounds.uri(ctx, sound),
            (3..5).associateWith { p -> nm.getNotificationChannel(Sounds.channel(p, sound))?.let { it.sound to it.importance } },
        )

    /** Post one row again, quietly, as Room has it: clears the spinner Android shows after an inline reply (#153). */
    fun repost(id: String, gen: Int): Unit = synchronized(acct.configLock) {
        // Under the sign-in lock and only for sign-in [gen]: a row read before a new sign-in never comes back stamped with its number (#951).
        if (acct.removed || gen != acct.configGen) return // a closed database would open again and bring the deleted file back
        val n = runCatching { acct.db.dao().get(id) }.getOrNull() ?: return // closed by a remove in between
        apply(TrayStep.plan(n, acct.muted).let { if (it is TrayStep.Show) TrayStep.Show(n, silent = true) else it })
    }

    fun apply(step: TrayStep) {
        when (step) {
            is TrayStep.Cancel -> { nm.cancel(tag(step.id), 0); UrgentAlertActivity.close(tag(step.id)) }
            is TrayStep.Show -> {
                if (step.n.state != Notif.ACTIVE) UrgentAlertActivity.close(tag(step.n.id)) // acked here or elsewhere (#1067)
                post(step.n, step.silent, step.again, step.liveAlert)
            }
        }
        summaries()
    }

    /**
     * Make the tray match the open rows: post what is missing, cancel what should be gone.
     * Android caps an app at about 50 notifications, stack summaries included (one per 2 or more rows).
     * ponytail: newest 40 only (32 when stacking); a "N more" summary if people hit it.
     */
    fun reconcile(rows: List<Notif>, muted: Set<String>) {
        val open = rows.map { it.id }.toSet()
        acct.keepHidden { it in open } // closed rows need no hiding
        dndLost() // a pass turned back on in Android's settings takes the #380 notice with it on the next sync or launch
        val hidden = acct.trayHidden // a sync can repost a row just before its swipe is saved: the next pass takes it out (#994)
        val want = rows.asSequence().filter { it.id !in hidden }.map { TrayStep.plan(it, muted) }.filterIsInstance<TrayStep.Show>()
            .sortedWith(compareByDescending<TrayStep.Show> { it.n.pinned }.thenByDescending { it.n.createdAt })
            .take(if (App.of(ctx).stack) 32 else 40).toList()
        val wantIds = want.map { tag(it.n.id) }.toSet()
        val showing = nm.activeNotifications.filter { it.id == 0 && owns(it.tag, tagPrefix) }.map { it.tag }.toSet()
        showing.filter { it !in wantIds }.forEach { nm.cancel(it, 0); UrgentAlertActivity.close(it) }
        want.filter { it.n.state != Notif.ACTIVE }.forEach { UrgentAlertActivity.close(tag(it.n.id)) }
        want.forEach { post(it.n, silent = true) } // reposting a showing one updates it (state, buttons) without a sound
        summaries()
    }

    /**
     * Quietly updates the small icon on currently displayed notifications and summaries belonging to [topics]
     * (e.g. after a per-topic status bar icon change, #1056), without reposting unrelated notifications or
     * summaries and without re-entering the image-loading or full-reconcile paths.
     */
    fun refreshTopics(topics: Set<String>, lookup: (String) -> Notif?) {
        if (topics.isEmpty()) return
        if (android.os.Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) return
        for (sbn in nm.activeNotifications) {
            when {
                sbn.id == 0 && owns(sbn.tag, tagPrefix) -> {
                    val n = lookup(sbn.tag.removePrefix(tagPrefix)) ?: continue
                    if (n.topic !in topics) continue
                    val updated = android.app.Notification.Builder.recoverBuilder(ctx, sbn.notification)
                        .setSmallIcon(StatusIcons.drawable(acct.topicStatusIcons.value[n.topic]))
                        .setOnlyAlertOnce(true)
                        .build()
                    nm.notify(sbn.tag, 0, updated)
                }
                sbn.id == SUMMARY_ID && owns(sbn.tag, group) -> {
                    val topic = sbn.tag.removePrefix(group)
                    if (topic !in topics) continue
                    val updated = android.app.Notification.Builder.recoverBuilder(ctx, sbn.notification)
                        .setSmallIcon(StatusIcons.drawable(acct.topicStatusIcons.value[topic]))
                        .build()
                    nm.notify(sbn.tag, SUMMARY_ID, updated)
                }
            }
        }
    }

    /** Takes every entry of this account out of the tray, for a removed server. Writes nothing: its files are going. */
    fun clear() {
        nm.activeNotifications.filter { (it.id == 0 && owns(it.tag, tagPrefix)) || (it.id == SUMMARY_ID && owns(it.tag, group)) }.forEach { nm.cancel(it.tag, it.id) }
        nm.cancel(dndTag, DND_ID) // its Do Not Disturb notice too (#921)
        dropUntagged()
    }

    /**
     * Stack by topic (#108): every topic with 2 or more rows showing gets a group summary, so Android folds
     * them into one stack. Summaries use int id [SUMMARY_ID] and the group key as tag. Rebuilt from what the
     * tray shows after every change. A summary is cancelled only once its stack is empty: Android cancels a
     * summary's children with it, so cancelling it at one row would take that row out of the tray too.
     */
    private fun summaries() {
        val active = nm.activeNotifications
        // Tag check too: the sync notice also uses id 1, with no tag.
        val shown = active.filter { it.id == SUMMARY_ID && owns(it.tag, group) }.map { it.tag }.toSet()
        val stacks = active.filter { it.id == 0 && owns(it.tag, tagPrefix) && owns(it.notification.group, group) }
            .groupBy { it.notification.group!! }.filter { (g, rows) -> rows.size >= 2 || g in shown }
        shown.filter { it !in stacks.keys }.forEach { nm.cancel(it, SUMMARY_ID) }
        if (stacks.isEmpty()) return
        val server = acct.serverUrl
        val main = PendingIntent.getActivity(ctx, 0, inbox(), PendingIntent.FLAG_IMMUTABLE)
        for ((group, rows) in stacks) {
            val topic = group.removePrefix(this.group)
            val ids = rows.map { it.tag.removePrefix(tagPrefix) }.toTypedArray()
            // Swiping the stack away dismisses exactly the rows it held, queued like any other swipe (one clear call).
            val delete = Intent(ctx, ActionReceiver::class.java)
                .setAction(ACTION_DISMISS_STACK)
                .setData(Uri.parse("clrd://stack/${Uri.encode(topic)}").buildUpon().appendQueryParameter("server", server).account().build())
                .putExtra(EXTRA_IDS, ids)
                .putExtra(EXTRA_SERVER, server)
            val b = NotificationCompat.Builder(ctx, rows.maxOf { it.notification.channelId })
                .setSmallIcon(StatusIcons.drawable(acct.topicStatusIcons.value[topic]))
                .setContentTitle(topic)
                .setContentText(ctx.resources.getQuantityString(R.plurals.tray_stack, rows.size, rows.size))
                .setSubText(sub(topic))
                .setGroup(group)
                .setGroupSummary(true)
                .setGroupAlertBehavior(NotificationCompat.GROUP_ALERT_CHILDREN) // the rows alert, the summary never does
                .setSilent(true)
                .setContentIntent(main)
                .setDeleteIntent(PendingIntent.getBroadcast(ctx, 0, delete, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            nm.notify(group, SUMMARY_ID, b.build())
        }
    }

    private fun post(n: Notif, silent: Boolean, again: Boolean = false, liveAlert: Boolean = false) {
        if (android.os.Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) return
        val app = App.of(ctx)
        if (n.id in acct.trayHidden) { // hidden by a bulk clear on this phone (#265): only a new alert brings it back
            if (silent || (n.pinned && !liveAlert && !again)) return
            acct.keepHidden { it != n.id }
        }
        val liveLine = n.liveLine(ctx)
        val message = Md.tray(n.message, n.isMarkdown && acct.formatting.value)
        val text = if (liveLine == null) message else android.text.TextUtils.concat(liveLine, "\n", message)
        val channel = Sounds.channel(n.priority, acct.sound)
        val b = NotificationCompat.Builder(ctx, channel)
            .setSmallIcon(StatusIcons.drawable(acct.topicStatusIcons.value[n.topic]))
            .setContentTitle(n.title.ifEmpty { n.topic })
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setSubText(
                sub(when {
                    n.reply.isNotEmpty() -> ctx.getString(R.string.tray_answered, n.replyText.ifEmpty { n.reply }, n.stateBy ?: ctx.getString(R.string.tray_another_device))
                    acct.drafts.containsKey(n.id) -> ctx.getString(R.string.tray_draft) // a tray reply cannot be prefilled; the app box has the text (#516)
                    n.state == Notif.ACKNOWLEDGED -> ctx.getString(R.string.tray_acked, n.stateBy ?: ctx.getString(R.string.tray_another_device))
                    else -> n.topic
                }),
            )
            .setWhen(n.createdAt)
            .setShowWhen(true)
            .setPriority(n.priority - 3) // PRIORITY_MIN..MAX for API < 26 builders; channels rule on 26+
            .setOnlyAlertOnce(!again) // updates to a showing notification stay quiet; a repeat rings again (#259)
            .setSilent(silent || n.silenced) // a server silence matched it (#328): show, no sound or vibration
            .setAutoCancel(false)
            .setOngoing(n.pinned)
            .setContentIntent(open(n))
            .setDeleteIntent(action(n, ACTION_DISMISS)) // a swipe only hides it on this phone (App.trayHidden)
        if (n.priority >= 5) b.setColor(0xFFC2410C.toInt())
        if (app.stack && !n.pinned) b.setGroup(group + n.topic)
        if (liveAlert && TrayStep.fullScreen(n, !silent, acct.fullScreenTopics, fullScreenAllowed(nm)) &&
            (nm.getNotificationChannel(channel)?.importance ?: 0) >= NotificationManager.IMPORTANCE_HIGH
        ) {
            val alert = Intent(ctx, UrgentAlertActivity::class.java)
                .setData(inbox().data)
                .putExtra(EXTRA_ID, tag(n.id)) // so a clear on any device closes it (#1067)
                .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            // One per card: PendingIntents match without extras, so a shared one would keep the first card's id.
            b.setFullScreenIntent(PendingIntent.getActivity(ctx, tag(n.id).hashCode(), alert, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT), true)
        }
        // Pictures never hold up a post: one not loaded yet is fetched in the background, then the tray is redrawn.
        val images = App.of(ctx).images
        n.icon.takeIf { it.isNotEmpty() }?.let { url ->
            images.cached(url, Images.ICON_PX, acct)?.let(b::setLargeIcon) ?: images.prefetch(url, Images.ICON_PX, acct, ::redraw)
        }
        n.file?.takeIf { it.isImage }?.let { f ->
            images.cached(f.url, Images.PICTURE_PX, acct)?.let { b.setStyle(NotificationCompat.BigPictureStyle().bigPicture(it).setSummaryText(text)) }
                ?: images.prefetch(f.url, Images.PICTURE_PX, acct, ::redraw)
        }
        TrayButton.pick(n).forEach {
            val label = if (it.res != 0) ctx.getString(it.res) else it.label
            // A text action answers inline (#153); it never touches the delete intent, so a swipe still only hides.
            if (it.text) b.addAction(
                NotificationCompat.Action.Builder(0, label, action(n, ACTION_REPLY, it.reply, typed = true))
                    .addRemoteInput(RemoteInput.Builder(EXTRA_TEXT).setLabel(label).build()).setAllowGeneratedReplies(false).build(),
            )
            else b.addAction(0, label, it.url?.let(::link) ?: it.reply?.let { r -> action(n, ACTION_REPLY, r) }
                ?: it.device?.let { d -> action(n, ACTION_DEVICE, index = d) } ?: action(n, it.action!!))
        }
        if (n.checkedAt != null && !n.isFinal) {
            b.extras.putString(LIVE_LINE, liveLine)
            tickLiveLines()
        }
        nm.notify(tag(n.id), 0, b.build())
    }

    private val liveTickQueued = AtomicBoolean()

    /** Redraw only showing tray entries whose line changed, with no server call. */
    private fun tickLiveLines() {
        if (!liveTickQueued.compareAndSet(false, true)) return
        val app = App.of(ctx)
        val gen = acct.configGen
        android.os.Handler(android.os.Looper.getMainLooper()).postDelayed({
            app.io.execute {
                synchronized(acct.configLock) {
                    liveTickQueued.set(false)
                    if (acct.removed || !acct.configured) return@synchronized
                    if (gen != acct.configGen) {
                        // A new sign-in may have posted while this timer was pending.
                        tickLiveLines()
                        return@synchronized
                    }
                    val active = nm.activeNotifications.filter {
                        it.id == 0 && owns(it.tag, tagPrefix) && it.notification.extras.containsKey(LIVE_LINE)
                    }
                    if (active.isNotEmpty()) tickLiveLines()
                    val dao = acct.db.dao()
                    for (entry in active) {
                        val n = dao.get(entry.tag.removePrefix(tagPrefix)) ?: continue
                        if (n.isFinal || n.id in acct.trayHidden) continue
                        if (n.liveLine(ctx) != entry.notification.extras.getString(LIVE_LINE)) post(n, silent = true)
                    }
                }
            }
        }, 30_000)
    }

    private val redrawing = AtomicBoolean()

    /**
     * A picture arrived: redraw the tray from Room, quietly. reconcile re-plans every row under the config lock,
     * so a notification cleared while its picture loaded stays gone. Many pictures at once make one redraw.
     */
    private fun redraw() {
        if (!redrawing.compareAndSet(false, true)) return
        val app = App.of(ctx)
        app.io.execute {
            redrawing.set(false)
            RoomStore(app, acct).reconcile()
        }
    }

    private fun open(n: Notif): PendingIntent {
        val url = n.click?.takeIf { it.length <= 2048 && (it.startsWith("https://", true) || it.startsWith("http://", true)) }
            ?.toHttpUrlOrNull()
        val i = url?.let { Intent(Intent.ACTION_VIEW, Uri.parse(it.toString())).addCategory(Intent.CATEGORY_BROWSABLE) }
            ?: inbox()
        return PendingIntent.getActivity(ctx, n.id.hashCode(), i, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    /**
     * The app's inbox. For a server other than account 0 the data URI names it (PendingIntents match on the URI,
     * and it says which inbox to show); account 0's stays as before, with no data.
     */
    private fun inbox() = Intent(ctx, MainActivity::class.java).setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        .apply { if (acct.id != 0) data = Uri.parse("clrd://open").buildUpon().account().build() }

    /** A sender link opens in the browser. The URL itself makes the PendingIntent unique. */
    private fun link(url: String) =
        PendingIntent.getActivity(
            ctx, 0,
            // BROWSABLE: only apps that accept links from a browser may open it, as if tapped on a web page.
            Intent(Intent.ACTION_VIEW, Uri.parse(url)).addCategory(Intent.CATEGORY_BROWSABLE),
            PendingIntent.FLAG_IMMUTABLE,
        )

    private fun action(n: Notif, action: String, reply: String? = null, index: Int? = null, typed: Boolean = false): PendingIntent {
        val server = acct.serverUrl // a tap after a server switch must not reach the new server
        val i = Intent(ctx, ActionReceiver::class.java)
            .setAction(action)
            // unique per (server, id, action, reply) so PendingIntents do not collide or take over each other's extras
            .setData(
                Uri.parse("clrd://n/${n.id}/$action").buildUpon().appendQueryParameter("server", server).account()
                    // a reply also carries the version shown, so a tap on an older post cannot send a newer seq
                    .apply { if (reply != null) appendQueryParameter("reply", reply).appendQueryParameter("seq", "${n.seq}") }
                    .apply { if (typed) appendQueryParameter("text", "1") }
                    // a device button carries its index and the version shown, so a tap runs only the button it showed
                    .apply { if (index != null) appendQueryParameter("i", "$index").appendQueryParameter("seq", "${n.seq}") }.build(),
            )
            .putExtra(EXTRA_ID, n.id)
            .putExtra(EXTRA_PINNED, n.pinned)
            .putExtra(EXTRA_SERVER, server)
            .putExtra(EXTRA_REPLY, reply)
            .putExtra(EXTRA_SEQ, n.seq)
            .putExtra(EXTRA_INDEX, index ?: -1)
        // Only the typed answer is mutable: Android writes the text into it. The explicit receiver keeps it ours.
        val mutable = if (typed && android.os.Build.VERSION.SDK_INT >= 31) PendingIntent.FLAG_MUTABLE else if (typed) 0 else PendingIntent.FLAG_IMMUTABLE
        return PendingIntent.getBroadcast(ctx, 0, i, mutable or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    companion object {
        private const val LIVE_LINE = "clrd.live_line"
        const val SERVICE_CHANNEL = "sync"
        const val ACTION_ACK = "me.itsjustin.clrd.ACK"
        const val ACTION_SNOOZE = "me.itsjustin.clrd.SNOOZE"
        const val ACTION_DISMISS = "me.itsjustin.clrd.DISMISS" // the delete intent only
        const val ACTION_CLEAR = "me.itsjustin.clrd.CLEAR" // the Clear button
        const val ACTION_REPLY = "me.itsjustin.clrd.REPLY"
        const val ACTION_DEVICE = "me.itsjustin.clrd.DEVICE"
        const val ACTION_DISMISS_STACK = "me.itsjustin.clrd.DISMISS_STACK"
        const val EXTRA_IDS = "ids"
        const val GROUP = "topic:"
        /** Another account's row tag or group key (#78); account 0 leaves these alone. */
        private val OTHER = Regex("^(a|$GROUP)\\d+:")
        /** The account id in a tap's data URI (#78); absent means account 0. */
        const val QUERY_ACCOUNT = "account"
        /** The sign-in a tap was posted for (#860); absent means 0. */
        const val QUERY_GEN = "gen"
        /** The data of [inbox] past account 0, with [QUERY_ACCOUNT]; [MainActivity] matches on it. */
        const val OPEN = "clrd://open"
        const val SUMMARY_ID = 1
        const val DND_ID = 2 // the tray rebuild cancels only ids 0 and 1, so it never touches this notice
        fun fullScreenAllowed(manager: NotificationManager) =
            Build.VERSION.SDK_INT < 34 || manager.canUseFullScreenIntent()

        const val EXTRA_ID = "id"
        const val EXTRA_PINNED = "pinned"
        const val EXTRA_SERVER = "server"
        const val EXTRA_REPLY = "reply"
        const val EXTRA_SEQ = "seq"
        const val EXTRA_TEXT = "text" // the RemoteInput key of a typed answer (#153)
        const val EXTRA_INDEX = "index"
    }
}
