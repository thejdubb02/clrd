package me.itsjustin.clrd

import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #583: Light, Dark or System is kept on the shown server as this device's choice, in both directions. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class AppearanceSyncTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val server = MockWebServer()

    @Before fun setUp() {
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
    }

    @After fun tearDown() = server.shutdown()

    private fun drain() = app.io.submit {}.get(30, TimeUnit.SECONDS)
    private val unsent get() = app.prefs.getBoolean(App.UNSENT, false)

    @Test fun aPickGoesToTheServer() {
        server.enqueue(MockResponse().setBody("{}"))
        app.pickAppearance("dark")
        drain()
        val r = server.takeRequest(5, TimeUnit.SECONDS)!!
        assertEquals("PUT /api/v1/devices/this", "${r.method} ${r.bare}")
        assertEquals("dark", JSONObject(r.body.readUtf8()).getString("appearance"))
        assertEquals("dark", app.appearance.value)
        assertFalse(unsent)
    }

    @Test fun theServersChoiceShowsHere() {
        app.saveSettings(JSONObject("""{"appearance":"light"}""")) // picked on the web for this device
        assertEquals("light", app.appearance.value)
        app.saveSettings(JSONObject("""{"appearance":"sepia"}""")) // a value this build does not know
        app.io.submit { app.saveSettings(JSONObject("""{"sound":"bell"}""")) }.get(30, TimeUnit.SECONDS) // an older server sends none; Room refuses the main thread
        assertEquals("light", app.appearance.value)
    }

    @Test fun aPickTheServerRefusedWinsAndIsSentAgain() {
        server.enqueue(MockResponse().setResponseCode(503))
        app.pickAppearance("dark")
        drain()
        server.takeRequest(5, TimeUnit.SECONDS)
        assertTrue(unsent)
        server.enqueue(MockResponse().setBody("{}"))
        app.saveSettings(JSONObject("""{"appearance":"system"}""")) // the next connect still has the old one
        drain()
        assertEquals("dark", app.appearance.value)
        assertEquals("dark", JSONObject(server.takeRequest(5, TimeUnit.SECONDS)!!.body.readUtf8()).getString("appearance"))
        assertFalse(unsent)
    }

    @Test fun aPickIsSentAgainWhenTheServerHasNoneYet() {
        server.enqueue(MockResponse().setResponseCode(503))
        app.pickAppearance("light")
        drain()
        server.takeRequest(5, TimeUnit.SECONDS)
        server.enqueue(MockResponse().setBody("{}"))
        app.io.submit { app.saveSettings(JSONObject("""{"sound":"bell"}""")) }.get(30, TimeUnit.SECONDS) // the next connect, no appearance stored
        drain()
        assertEquals("light", JSONObject(server.takeRequest(5, TimeUnit.SECONDS)!!.body.readUtf8()).getString("appearance"))
        assertFalse(unsent)
    }

    /** A server not shown keeps its choice for later: it shows once that server is opened, not before. */
    @Test fun eachServerShowsItsOwnChoice() {
        val b = app.addAccount("https://b.example", "")
        try {
            app.saveSettings(JSONObject("""{"appearance":"system"}"""))
            b.saveSettings(JSONObject("""{"appearance":"dark"}"""))
            assertEquals("system", app.appearance.value)
            app.show(b.id)
            assertEquals("dark", app.appearance.value)
            app.show(0)
            assertEquals("system", app.appearance.value)
        } finally { app.show(0); b.db.close() }
    }
}
