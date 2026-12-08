package me.itsjustin.clrd

import android.Manifest
import android.app.NotificationManager
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #1056: per-topic monochrome status bar icons on Android, synced through settings and settable via API. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class StatusIconsTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val nm = app.getSystemService(NotificationManager::class.java)
    private val server = MockWebServer()

    @Before fun setUp() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
    }

    @After fun tearDown() {
        server.shutdown()
        app.prefs.edit().remove("stack").commit()
        onIo { app.saveServer(app.serverUrl, "") }
    }

    private fun <T> onIo(f: () -> T): T = app.io.submit(f).get(30, TimeUnit.SECONDS)
    private fun row(id: String, topic: String) =
        Notif(id, topic, "T", "m", 3, "", null, "[]", Notif.ACTIVE, null, null, 1, System.currentTimeMillis(), 1)

    @Test fun everyBuiltInNameHasItsOwnDrawableAndUnknownFallsBack() {
        val drawables = StatusIcons.NAMES.map(StatusIcons::drawable)
        assertEquals(StatusIcons.NAMES.size, drawables.distinct().size)
        drawables.forEach { assertNotEquals(R.drawable.ic_stat_clrd, it) }
        assertEquals(R.drawable.ic_stat_clrd, StatusIcons.drawable(null))
        assertEquals(R.drawable.ic_stat_clrd, StatusIcons.drawable(""))
        assertEquals(R.drawable.ic_stat_clrd, StatusIcons.drawable("unknown-future-icon"))
        assertEquals("", StatusIcons.known("unknown-future-icon"))
        assertEquals("server", StatusIcons.known("server"))
    }

    @Test fun trayUsesTopicStatusIconForRowsAndSummariesAndRedrawsOnChange() {
        app.stack = true
        val rows = listOf(row("a", "infra"), row("b", "infra"), row("c", "other"))
        onIo { app.db.dao().applyAll(rows, 1) }
        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{"infra":"server","bad":"nope"}}""")) }
        // Wait for the reconcile queued by saveSettings to finish.
        onIo {}

        assertEquals(mapOf("infra" to "server"), app.topicStatusIcons.value)
        assertEquals(R.drawable.ic_stat_server, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_server, shadowOf(nm).getNotification(Tray.GROUP + "infra", Tray.SUMMARY_ID).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_clrd, shadowOf(nm).getNotification("c", 0).smallIcon.resId)

        // Updating or clearing topic_status_icons redraws the already-shown tray notifications.
        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{"infra":"alert"}}""")) }
        onIo {}
        assertEquals(R.drawable.ic_stat_alert, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_alert, shadowOf(nm).getNotification(Tray.GROUP + "infra", Tray.SUMMARY_ID).smallIcon.resId)

        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{}}""")) }
        onIo {}
        assertEquals(emptyMap<String, String>(), app.topicStatusIcons.value)
        assertEquals(R.drawable.ic_stat_clrd, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
    }

    @Test fun saveTopicStatusIconPutsAndRollsBackOnError() {
        server.enqueue(MockResponse().setBody("""{"topic":"infra","status_icon":"mail"}"""))
        assertNull(onIo { app.saveTopicStatusIcon("infra", "mail") })
        val req = server.takeRequest(5, TimeUnit.SECONDS)!!
        assertEquals("PUT /api/v1/topics/infra", "${req.method} ${req.requestUrl!!.encodedPath}")
        assertEquals("""{"status_icon":"mail"}""", req.body.readUtf8())
        assertEquals(mapOf("infra" to "mail"), app.topicStatusIcons.value)

        // Error rolls back to the last saved value.
        server.enqueue(MockResponse().setResponseCode(403).setBody("""{"error":"forbidden"}"""))
        val err = onIo { app.saveTopicStatusIcon("infra", "home") }
        assertTrue(err != null && err.contains("403"))
        assertEquals(mapOf("infra" to "mail"), app.topicStatusIcons.value)

        // Switching server clears the cached map.
        onIo { app.saveServer(app.serverUrl, "other-token") }
        assertEquals(emptyMap<String, String>(), app.topicStatusIcons.value)
    }
}
