package me.itsjustin.clrd

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SnoozeTest {
    @Test fun wallTimesSurviveDaylightSavingAndQueueDelay() {
        val now = java.time.ZonedDateTime.parse("2026-03-07T20:00:00-05:00[America/New_York]")
        assertNull(snoozeAt(now, false))
        assertEquals(now, snoozeAt(now.minusMinutes(1), false))
        val morning = snoozeAt(now, true)!!
        assertEquals(9, morning.hour)
        val ms = now.toInstant().toEpochMilli()
        assertEquals("43200000ms", JSONObject(untilBody(morning, ms)!!).getString("for"))
        assertNull(untilBody(now, ms))
    }

    @Test fun silencesUseTheExistingServerList() {
        okhttp3.mockwebserver.MockWebServer().use { server ->
            server.enqueue(okhttp3.mockwebserver.MockResponse().setBody("""{"silences":[{"id":"s1","topic":"ci"}]}"""))
            val api = Api(okhttp3.OkHttpClient(), server.url("/").toString(), "test")
            assertEquals("s1", api.silences().single().getString("id"))
            assertEquals("/api/v1/silences?subscribed=mine", server.takeRequest().path)
        }
    }

    @Test fun silenceTargetsOneTopic() {
        val body = JSONObject(silenceBody(" ci ", "8h"))
        assertEquals("ci", body.getString("topic"))
        assertEquals("8h", body.getString("for"))
    }

    @Test fun labelsMatchTheWeb() {
        assertEquals("1 hour", snoozeLabel("1h"))
        assertEquals("2 days", snoozeLabel("48h"))
        assertEquals("90 min", snoozeLabel("90m"))
        assertEquals("90 min", snoozeLabel("1h30m"))
        assertEquals("1.5h", snoozeLabel("1.5h")) // anything else as typed
    }

    @Test fun readsEveryDurationTheServerDoes() { // #508
        assertEquals(5_400_000L, goMillis("1.5h"))
        assertEquals(500L, goMillis("500ms"))
        assertEquals(5_400_000L, goMillis("1h30m"))
        assertEquals(172_800_000L, goMillis("2d"))
        assertNull(goMillis("1x"))
        assertNull(goMillis("h"))
        assertNull(goMillis(""))
    }

    @Test fun typedTimesSendDaysAsHours() {
        assertEquals(listOf("15m", "48h", "4h"), Snooze.parse(" 15m, 2d,,4h "))
        assertEquals(listOf("99999999999999999999d"), Snooze.parse("99999999999999999999d")) // too big: left for the server to refuse
    }

    @Test fun aDefaultOutsideTheListIsIgnored() {
        assertNull(Snooze.from(JSONObject("""{"snooze_intervals":["1h"],"snooze_default":"4h"}""")))
        assertNull(Snooze.from(JSONObject("""{"render_formatting":true}""")))
        assertEquals("""{"for":"4h"}""", Snooze.body("4h"))
    }
}
