package me.itsjustin.clrd

import android.content.Context
import androidx.room.ColumnInfo
import androidx.room.Entity
import androidx.room.PrimaryKey
import org.json.JSONArray
import org.json.JSONObject
import java.time.OffsetDateTime

/** One clrd notification, as the server sends it (docs/SPEC.md section 2). */
@Entity(tableName = "notif")
data class Notif(
    @PrimaryKey val id: String,
    val topic: String,
    val title: String,
    val message: String,
    val priority: Int,
    val tags: String, // comma separated
    val click: String?,
    val actions: String, // raw JSON array of {label, url} or {label, reply}
    val state: String,
    val stateBy: String?,
    val snoozeUntil: Long?, // epoch ms
    val createdAt: Long, // epoch ms
    val updatedAt: Long, // epoch ms
    val seq: Long,
    @ColumnInfo(defaultValue = "") val reply: String = "", // the reply action tapped, "" until someone answers
    @ColumnInfo(defaultValue = "") val icon: String = "", // http(s) image URL, "" if none
    @ColumnInfo(defaultValue = "") val attachment: String = "", // raw JSON object, "" if none
    @ColumnInfo(defaultValue = "markdown") val format: String = "markdown", // or "text": shown exactly as sent
    @ColumnInfo(defaultValue = "0") val silenced: Boolean = false, // a server silence matched this event: show, never alert (#328)
    @ColumnInfo(defaultValue = "") val marks: String = "", // raw JSON array of {by, mark, note, link}, "" if none
    @ColumnInfo(defaultValue = "0") val pinned: Boolean = false,
    @ColumnInfo(defaultValue = "") val color: String = "",
    val checkedAt: Long? = null,
    val staleAt: Long? = null,
    val recoveredAt: Long? = null,
    @ColumnInfo(defaultValue = "") val replyText: String = "", // what was typed for a text action (#153), shown as plain text
) {
    /** Who saw or actioned it, for the card: "stew actioned: filed relay#512". */
    val markLines: List<String> get() = runCatching {
        val a = JSONArray(marks)
        (0 until a.length()).map { a.getJSONObject(it) }.map { m ->
            "${m.optString("by")} ${m.optString("mark")}" + (m.optString("note").takeIf { it.isNotEmpty() }?.let { ": $it" } ?: "")
        }
    }.getOrDefault(emptyList())

    /** The mark from [byId] (this phone's, from `ready`), or null. Never guessed: no id, no mark (#451). */
    fun markBy(byId: String): JSONObject? = if (byId.isEmpty()) null else runCatching {
        val a = JSONArray(marks)
        (0 until a.length()).map { a.getJSONObject(it) }.firstOrNull { it.optString("by_id") == byId }
    }.getOrNull()

    val isFinal get() = state == DISMISSED || state == RESOLVED
    val retainedRecovery get() = state == RESOLVED && recoveredAt != null

    fun liveLine(ctx: Context, now: Long = System.currentTimeMillis()): String? {
        fun age(since: Long): String {
            val min = since / 60_000
            return when {
                min < 1 -> ctx.getString(R.string.live_under_minute)
                min < 60 -> ctx.getString(R.string.live_minutes, min)
                min < 1440 -> ctx.getString(R.string.live_hours, min / 60)
                else -> ctx.getString(R.string.live_days, min / 1440)
            }
        }
        recoveredAt?.let { at ->
            val time = android.text.format.DateFormat.getTimeFormat(ctx).format(java.util.Date(at))
            return ctx.getString(R.string.live_recovered, time, age(at - createdAt))
        }
        val checked = checkedAt?.takeUnless { isFinal } ?: return null
        return when {
            staleAt != null && now >= staleAt -> ctx.getString(R.string.live_stale, age(now - checked))
            now - checked < 60_000 -> ctx.getString(R.string.live_checked_now)
            else -> ctx.getString(R.string.live_checked, age(now - checked))
        }
    }

    /** The one file this notification carries, or null (docs/SPEC.md section 2, "Attachments"). */
    val file: Attachment? get() = Attachment.parse(attachment)

    val isMarkdown get() = format != "text"

    /** Copy: the title, a blank line, the message, then click on its own line (docs/SPEC.md section 2). Empty parts are left out. */
    fun copyText() = listOf(title, message).filter { it.isNotEmpty() }.joinToString("\n\n") + (click?.takeIf { it.isNotEmpty() }?.let { "\n$it" } ?: "")

    /** Share: the subject carries the title, so the text is the message plus click. */
    fun shareText() = listOfNotNull(message.takeIf { it.isNotEmpty() }, click?.takeIf { it.isNotEmpty() }).joinToString("\n")

    /** Each action that carries an address, one "Label: address" per line. */
    private fun links() = runCatching {
        val a = JSONArray(actions)
        (0 until a.length()).map { a.getJSONObject(it) }.filter { it.optString("url").isNotEmpty() }.joinToString("") { "\n${it.optString("label")}: ${it.optString("url")}" }
    }.getOrDefault("")

    companion object {
        /** Copy of several cards (docs/SPEC.md section 2): each card's copy and its links, a rule between cards. */
        fun copyAll(rows: List<Notif>) = rows.joinToString("\n\n---\n\n") { it.copyText() + it.links() }

        const val ACTIVE = "active"
        const val ACKNOWLEDGED = "acknowledged"
        const val SNOOZED = "snoozed"
        const val DISMISSED = "dismissed"
        const val RESOLVED = "resolved"

        fun fromJson(o: JSONObject) = Notif(
            id = o.getString("id"),
            topic = o.optString("topic"),
            title = o.str("title") ?: "",
            message = o.str("message") ?: "",
            priority = o.optInt("priority", 3).coerceIn(1, 5),
            tags = o.optJSONArray("tags")?.let { a -> (0 until a.length()).joinToString(",") { a.getString(it) } } ?: "",
            click = o.str("click"),
            actions = (o.optJSONArray("actions") ?: JSONArray()).toString(),
            state = o.optString("state", ACTIVE),
            stateBy = o.str("state_by"),
            snoozeUntil = o.str("snooze_until")?.let(::millis),
            createdAt = o.str("created_at")?.let(::millis) ?: 0,
            updatedAt = o.str("updated_at")?.let(::millis) ?: 0,
            seq = o.optLong("seq"),
            reply = o.str("reply") ?: "",
            replyText = o.str("reply_text") ?: "",
            checkedAt = o.str("checked_at")?.let(::millis),
            staleAt = o.str("stale_at")?.let(::millis),
            recoveredAt = o.str("recovered_at")?.let(::millis),
            icon = o.str("icon") ?: "", // events logged before the server had icons leave it out
            attachment = o.optJSONObject("attachment")?.toString() ?: "",
            format = o.str("format") ?: "markdown", // events logged before formats existed are Markdown
            color = o.str("color").orEmpty(),
            pinned = o.optBoolean("pinned"),
            silenced = o.optBoolean("silenced"), // missing on events logged before silences: not silenced
            marks = o.optJSONArray("marks")?.takeIf { it.length() > 0 }?.toString() ?: "",
        )

        private fun millis(s: String) = OffsetDateTime.parse(s).toInstant().toEpochMilli()

        /** optString turns JSON null into "null"; this returns a real null. */
        private fun JSONObject.str(k: String): String? = if (isNull(k)) null else optString(k)
    }
}

/** A file on a notification. A [url] starting with one "/" is on our server and needs the token; anything else is an outside link. */
data class Attachment(val name: String, val url: String, val type: String, val size: Long) {
    val isOurs get() = Images.isServerPath(url)
    val isImage get() = type in IMAGES

    companion object {
        /** The types the server shows inline (docs/SPEC.md section 2); everything else is a download. */
        private val IMAGES = setOf("image/png", "image/jpeg", "image/gif", "image/webp")

        fun parse(raw: String): Attachment? {
            val o = runCatching { JSONObject(raw) }.getOrNull() ?: return null
            val url = o.optString("url")
            if (!Images.isServerPath(url) && !url.startsWith("https://", true) && !url.startsWith("http://", true)) return null
            return Attachment(o.optString("name").ifEmpty { "attachment" }, url, o.optString("type"), o.optLong("size"))
        }
    }
}

/** A user action waiting to reach the server. Saved before any network call so a swipe made offline is not lost. */
@Entity(tableName = "pending")
data class Pending(
    @PrimaryKey(autoGenerate = true) val key: Long = 0,
    val notifId: String,
    val action: String, // ack | snooze | dismiss | reopen | reply
    val body: String = "{}",
    /** Its outcome message has shown, so a retry, even after a restart, does not show it again (#383). */
    @ColumnInfo(defaultValue = "0") val told: Boolean = false,
)

/** One-row table: the highest event seq applied. Kept in the same database so it commits with the rows it covers. */
@Entity(tableName = "meta")
data class Meta(@PrimaryKey val k: String, val v: Long)

/**
 * Per notification, the seq of the row the server sent back after this phone's own state change (Clear, Undo, Ack,
 * Snooze, reply). A repeat older than that was sent before the change and never rings it again (#550). In Room, so a
 * restart between the answer and a late repeat keeps it (#561); dropped with its notification.
 */
@Entity(tableName = "answer")
data class Answer(@PrimaryKey val id: String, val seq: Long)
