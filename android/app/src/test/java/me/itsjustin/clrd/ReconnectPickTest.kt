package me.itsjustin.clrd

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #1012: a browser sign-in approved on the phone can take back a signed-out browser row. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class ReconnectPickTest {
    private val server = MockWebServer().apply { start() }
    private val api = Api(OkHttpClient(), server.url("/").toString(), "tok")

    @get:Rule val rule = createComposeRule()

    @After fun tearDown() = server.shutdown()

    private fun row(id: String, detail: String) = org.json.JSONObject("""{"id":"$id","name":"Firefox","kind":"browser","detail":"$detail","can_reconnect":true}""")

    @Test fun approveIsANewDeviceUntilARowIsPicked() {
        val picks = mutableListOf<String?>()
        val ask = PairUi.Ask(api, "code1234code1234", "Firefox", "https://clrd.example", listOf(row("b1", "Firefox 120 on Linux"), row("b2", "Firefox 121 on Windows")))
        rule.setContent { PairDialog(ask, {}, { _, pick -> picks += pick }, {}) }
        rule.onNodeWithText("Sign in as").assertExists()
        rule.onNodeWithText("Firefox 121 on Windows", substring = true).assertExists() // two rows named Firefox still differ
        rule.onNodeWithText("Approve").performClick()
        rule.onNodeWithText("Firefox 121 on Windows", substring = true).performClick()
        rule.onNodeWithText("Approve").performClick()
        rule.onNodeWithText("A new device").performClick()
        rule.onNodeWithText("Approve").performClick()
        assertEquals(listOf(null, "b2", null), picks)
    }

    @Test fun aPickedRowGoneAsksAgainAndOtherErrorsDoNot() {
        val ask = PairUi.Ask(api, "code1234code1234", "Firefox", "https://clrd.example")
        val note = { e: Exception? -> PairUi.Note(e?.message ?: "done") }
        server.enqueue(MockResponse().setResponseCode(409))
        server.enqueue(MockResponse().setBody("""{"devices":[{"id":"b3","name":"Firefox","kind":"browser","can_reconnect":true}]}"""))
        val again = approved(ask, "b1", "gone", note) as PairUi.Ask
        assertEquals("gone", again.note)
        assertEquals(listOf("b3"), again.again.map { it.getString("id") })
        server.enqueue(MockResponse().setResponseCode(404))
        assertEquals(true, approved(ask, null, "gone", note) is PairUi.Note) // no pick: the code itself expired
    }

    @Test fun rowsOfOneNameAndBrowserDifferByWhen() { // #1018
        val ctx = androidx.test.core.app.ApplicationProvider.getApplicationContext<android.content.Context>()
        val seen = row("b1", "Firefox 120 on Linux").put("linked_at", "2026-01-01T10:00:00Z").put("last_seen_at", "2026-03-04T10:00:00Z")
        val never = row("b2", "Firefox 120 on Linux").put("linked_at", "2026-02-03T10:00:00Z")
        val a = againLine(ctx, seen); val b = againLine(ctx, never)
        assertEquals(true, a.startsWith("Firefox 120 on Linux, seen "))
        assertEquals(true, b.startsWith("Firefox 120 on Linux, linked "))
        assertEquals(false, a.substringAfter("seen ") == b.substringAfter("linked ")) // different times
        assertEquals("never seen", againLine(ctx, org.json.JSONObject("""{"id":"b3","name":"Firefox"}""")))
    }

    @Test fun noOldRowsMeansNoList() {
        rule.setContent { PairDialog(PairUi.Ask(api, "code1234code1234", "Firefox", "https://clrd.example"), {}, { _, _ -> }, {}) }
        rule.onNodeWithText("Sign in as").assertDoesNotExist()
    }

    @Test fun onlySignedOutBrowserRowsAreOffered() {
        server.enqueue(MockResponse().setBody("""{"devices":[
            {"id":"b1","name":"Firefox","kind":"browser","can_reconnect":true},
            {"id":"b2","name":"Firefox","kind":"browser","can_reconnect":false},
            {"id":"p1","name":"Pixel","kind":"phone","can_reconnect":true},
            {"id":"t1","name":"tok","kind":"token"}]}"""))
        assertEquals(listOf("b1"), api.reconnectable().map { it.getString("id") })
        assertEquals("/api/v1/devices?all=1&subscribed=mine", server.takeRequest(5, TimeUnit.SECONDS)!!.path)
    }

    @Test fun noListMeansANewDeviceOnly() {
        server.enqueue(MockResponse().setResponseCode(500))
        assertEquals(emptyList<Any>(), api.reconnectable())
    }

    @Test fun thePickGoesOnTheApproveAndNoPickSendsNone() {
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(MockResponse().setResponseCode(204))
        api.pairApprove("code1234code1234", "b1")
        api.pairApprove("code1234code1234")
        assertEquals("""{"reconnect":"b1"}""", server.takeRequest(5, TimeUnit.SECONDS)!!.body.readUtf8())
        assertEquals("{}", server.takeRequest(5, TimeUnit.SECONDS)!!.body.readUtf8())
    }
}
