package me.itsjustin.clrd

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Event JSON in, tray step out. The cancel cases are the headline feature. */
class TrayStepTest {
    private fun event(state: String, topic: String = "backups", actions: String = "[]", reply: String = "") = Notif.fromJson(
        JSONObject(
            """{"id":"n1","topic":"$topic","title":"Backup failed","message":"disk full","priority":4,
               "tags":["warning","disk"],"click":null,"actions":$actions,"state":"$state","state_by":"phone",
               "snooze_until":null,"reply":"$reply","created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-19T10:05:00Z","seq":7}""",
        ),
    )

    @Test fun activeShowsLoud() = assertEquals(TrayStep.Show(event("active"), silent = false), TrayStep.plan(event("active"), emptySet()))

    @Test fun acknowledgedStaysQuietly() = assertEquals(TrayStep.Show(event("acknowledged"), silent = true), TrayStep.plan(event("acknowledged"), emptySet()))

    @Test fun dismissedElsewhereCancels() = assertEquals(TrayStep.Cancel("n1"), TrayStep.plan(event("dismissed"), emptySet()))

    @Test fun resolvedCancels() = assertEquals(TrayStep.Cancel("n1"), TrayStep.plan(event("resolved"), emptySet()))

    @Test fun retainedRecoveryStaysQuietUntilCleared() {
        val n = Notif.fromJson(JSONObject("""{"id":"n1","state":"resolved","checked_at":"2026-11-19T10:04:00Z","recovered_at":"2026-11-19T10:04:00Z"}"""))
        assertEquals(1795082640000L, n.checkedAt)
        assertEquals(n.checkedAt, n.recoveredAt)
        assertEquals(TrayStep.Show(n, silent = true), TrayStep.plan(n, emptySet()))
        assertEquals(listOf(TrayButton.CLEAR), TrayButton.pick(n))
        assertEquals(TrayStep.Cancel(n.id), TrayStep.plan(n.copy(state = Notif.DISMISSED), emptySet()))
    }

    @Test fun snoozedCancels() = assertEquals(TrayStep.Cancel("n1"), TrayStep.plan(event("snoozed"), emptySet()))

    /** #328: the server's silenced flag is read; a missing one (older event) means not silenced. */
    @Test fun readsSilenced() {
        assertTrue(Notif.fromJson(JSONObject("""{"id":"n1","state":"active","silenced":true}""")).silenced)
        assertEquals(false, Notif.fromJson(JSONObject("""{"id":"n1","state":"active"}""")).silenced)
    }

    @Test fun pinnedRowsParseAndStillCancelWhenCleared() {
        val json = JSONObject("""{"id":"n1","state":"active"}""")
        assertEquals(false, Notif.fromJson(json).pinned)
        val pinned = Notif.fromJson(json.put("pinned", true))
        assertTrue(pinned.pinned)
        assertEquals(TrayStep.Show(pinned, silent = false), TrayStep.plan(pinned, emptySet()))
        assertEquals(TrayStep.Cancel("n1"), TrayStep.plan(pinned.copy(state = Notif.RESOLVED), emptySet()))
    }

    @Test fun fullScreenRequiresLiveUrgentAlertOnAnOptedInTopicWithAccess() {
        val urgent = event(Notif.ACTIVE).copy(priority = 5)
        val enabled = setOf(urgent.topic)
        assertTrue(TrayStep.fullScreen(urgent, true, enabled, true))
        assertEquals(false, TrayStep.fullScreen(urgent, false, enabled, true))
        assertEquals(false, TrayStep.fullScreen(urgent, true, emptySet(), true))
        assertEquals(false, TrayStep.fullScreen(urgent, true, enabled, false))
        assertEquals(false, TrayStep.fullScreen(urgent.copy(priority = 4), true, enabled, true))
        assertEquals(false, TrayStep.fullScreen(urgent.copy(silenced = true), true, enabled, true))
        assertEquals(false, TrayStep.fullScreen(urgent.copy(state = Notif.ACKNOWLEDGED), true, enabled, true))
    }

    @Test fun mutedTopicNeverShows() = assertEquals(TrayStep.Cancel("n1"), TrayStep.plan(event("active", "noisy"), setOf("noisy")))

    @Test fun parsesEveryField() {
        val n = event("acknowledged")
        assertEquals("n1", n.id)
        assertEquals("backups", n.topic)
        assertEquals("Backup failed", n.title)
        assertEquals("disk full", n.message)
        assertEquals(4, n.priority)
        assertEquals("warning,disk", n.tags)
        assertNull(n.click) // JSON null must not become the string "null"
        assertNull(n.snoozeUntil)
        assertEquals("phone", n.stateBy)
        assertEquals(1795082400000L, n.createdAt)
        assertEquals(1795082700000L, n.updatedAt)
        assertEquals(7L, n.seq)
        assertEquals("", n.reply)
        assertTrue(!n.isFinal)
    }

    private val ours = mapOf(R.string.tray_ack to "Ack", R.string.tray_snooze to "Snooze", R.string.tray_clear to "Clear", R.string.tray_open to "Open")
    private fun TrayButton.text() = if (res != 0) ours.getValue(res) else label
    private fun labels(state: String, actions: String = "[]") = TrayButton.pick(event(state, actions = actions)).map { it.text() }
    private fun links(n: Int) = (1..n).joinToString(",", "[", "]") { """{"label":"L$it","url":"https://x.example/$it"}""" }

    @Test fun noSenderLinksKeepsOurThree() = assertEquals(listOf("Ack", "Snooze", "Clear"), labels("active"))

    @Test fun ackedHasNoAck() = assertEquals(listOf("Snooze", "Clear"), labels("acknowledged"))

    @Test fun oneLinkDropsSnooze() = assertEquals(listOf("L1", "Ack", "Clear"), labels("active", links(1)))

    @Test fun twoLinksAtMostThenAck() = assertEquals(listOf("L1", "L2", "Ack"), labels("active", links(3)))

    @Test fun twoLinksOnAnAckedOneThenClear() = assertEquals(listOf("L1", "L2", "Clear"), labels("acknowledged", links(2)))

    @Test fun onlyWebLinksBecomeButtons() {
        val actions = """[{"label":"Bad","url":"intent://x#Intent;end"},{"label":"","url":"HTTPS://x.example"},{"label":"No url"},{"label":"Huge","url":"https://x.example/${"a".repeat(2048)}"}]"""
        val b = TrayButton.pick(event("active", actions = actions))
        assertEquals(listOf("Open", "Ack", "Clear"), b.map { it.text() })
        assertEquals("https://x.example", b[0].url)
    }

    private val yesNo = """[{"label":"Yes","reply":"yes"},{"label":"","reply":"no"},{"label":"L1","url":"https://x.example/1"}]"""

    @Test fun repliesComeFirst() {
        val b = TrayButton.pick(event("active", actions = yesNo))
        assertEquals(listOf("Yes", "no", "L1"), b.map { it.text() }) // an empty label shows the reply itself
        assertEquals(listOf("yes", "no", null), b.map { it.reply })
    }

    @Test fun aTextActionIsMarkedAndItsAnswerIsRead() { // #153
        val n = event("active", actions = """[{"label":"Yes","reply":"yes"},{"label":"Other","reply":"other","text":true}]""")
        assertEquals(listOf(false, true), TrayButton.replies(n).map { it.text })
        val answered = Notif.fromJson(JSONObject("""{"id":"n1","topic":"t","state":"acknowledged","reply":"other","reply_text":"ship *it*","seq":8}"""))
        assertEquals("ship *it*", answered.replyText)
    }

    @Test fun aTypedAnswerIsTrimmedAndOneTo1000Characters() { // #153: code points, as the server counts
        val body = JSONObject(TrayButton.typed("other", "  a\nb \n", 7)!!)
        assertEquals(listOf("other", "a\nb", 7L), listOf(body.getString("reply"), body.getString("text"), body.getLong("seq")))
        assertNull("only spaces", TrayButton.typed("other", " \n\t ", 7))
        assertEquals("NEL trims, as on the server", "x", JSONObject(TrayButton.typed("other", "\u0085x\u0085", 7)!!).getString("text"))
        val emoji = "\uD83D\uDE00" // one code point, two chars
        assertTrue("1000 emoji is 2000 chars but 1000 characters", TrayButton.typed("other", emoji.repeat(1000), 7) != null)
        assertNull("1001 is too many", TrayButton.typed("other", emoji.repeat(1001), 7))
    }

    @Test fun threeRepliesAtMost() {
        val four = (1..4).joinToString(",", "[", "]") { """{"label":"R$it","reply":"r$it"}""" }
        assertEquals(listOf("R1", "R2", "R3"), labels("active", four))
    }

    /** #366: an answer approves the whole text, so a text the tray may cut is answered in the app, where it shows in full. */
    @Test fun aTextTooLongForTheTrayIsAnsweredInTheApp() {
        val short = event("active", actions = yesNo)
        val long = short.copy(message = "x".repeat(TrayButton.TRAY_CHARS + 1))
        val tall = short.copy(message = "-a\n+b\n".repeat(TrayButton.TRAY_LINES))
        assertEquals(listOf("Yes", "no", "L1"), TrayButton.pick(short).map { it.text() })
        assertEquals(listOf("L1", "Ack", "Clear"), TrayButton.pick(long).map { it.text() })
        assertEquals("many short lines, as a diff is", listOf("L1", "Ack", "Clear"), TrayButton.pick(tall).map { it.text() })
        assertEquals("the app card still offers them", listOf("yes", "no"), TrayButton.replies(long).map { it.reply })
        val pic = short.copy(attachment = """{"name":"a.png","url":"https://x.example/a.png","type":"image/png","size":1}""")
        assertEquals("a picture shows the text as a summary only", listOf("L1", "Ack", "Clear"), TrayButton.pick(pic).map { it.text() })
    }

    @Test fun anAnsweredOneShowsNoReplies() {
        val n = event("acknowledged", actions = yesNo, reply = "yes")
        assertEquals("yes", n.reply)
        assertEquals(listOf("L1", "Snooze", "Clear"), TrayButton.pick(n).map { it.text() })
    }
}
