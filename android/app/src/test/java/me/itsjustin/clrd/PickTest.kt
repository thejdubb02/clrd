package me.itsjustin.clrd

import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PickTest {
    private fun n(title: String, message: String, click: String?, actions: String) =
        Notif(title, "t", title, message, 3, "", click, actions, Notif.ACTIVE, null, null, 1, 1, 1)

    /** The same text web/e2e/multi-select.mjs expects. */
    @Test fun copyKeepsTitleMessageAndLinksOfEveryCard() = assertEquals(
        "Pick two\n\nSecond body\n\n---\n\nPick one\n\nFirst body\nhttps://example.com/one\nLog: https://example.com/log",
        Notif.copyAll(listOf(
            n("Pick two", "Second body", null, """[{"label":"Approve","reply":"yes"}]"""),
            n("Pick one", "First body", "https://example.com/one", """[{"label":"Log","url":"https://example.com/log"}]"""),
        )),
    )
}
