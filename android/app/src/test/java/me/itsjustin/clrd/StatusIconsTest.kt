package me.itsjustin.clrd

import android.Manifest
import android.app.NotificationManager
import android.graphics.Bitmap
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.Buffer
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.ByteArrayOutputStream
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** #1056: per-topic monochrome status bar icons on Android, synced through settings and settable via API. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class StatusIconsTest {
    @get:Rule val rule = createComposeRule()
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

    /** Drains both workers of [Images.pool], then [App.io], so any async prefetch + redraw would finish before assertions. */
    private fun drainImagesAndIo() {
        val gate = CountDownLatch(2)
        val tasks = List(2) { app.images.pool.submit { gate.countDown(); gate.await(10, TimeUnit.SECONDS) } }
        tasks.forEach { it.get(30, TimeUnit.SECONDS) }
        onIo {}
    }

    private fun onePxPng(): ByteArray = ByteArrayOutputStream().apply {
        Bitmap.createBitmap(1, 1, Bitmap.Config.ARGB_8888).compress(Bitmap.CompressFormat.PNG, 100, this)
    }.toByteArray()
    private fun row(id: String, topic: String, createdAt: Long = 1L) =
        Notif(id, topic, "T", "m", 3, "", null, "[]", Notif.ACTIVE, null, null, createdAt, System.currentTimeMillis(), 1)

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
        val rows = listOf(row("a", "infra"), row("b", "infra"), row("c", "other"), row("d", "mail"), row("e", "mail"))
        onIo { app.db.dao().applyAll(rows, 1) }
        app.tray.reconcile(rows, emptySet())
        val mailSummaryBefore = shadowOf(nm).getNotification(Tray.GROUP + "mail", Tray.SUMMARY_ID)
        assertNotNull(mailSummaryBefore)

        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{"infra":"server","bad":"nope"}}""")) }
        // Wait for the refresh queued by saveSettings to finish.
        onIo {}

        assertEquals(mapOf("infra" to "server"), app.topicStatusIcons.value)
        assertEquals(R.drawable.ic_stat_server, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_server, shadowOf(nm).getNotification(Tray.GROUP + "infra", Tray.SUMMARY_ID).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_clrd, shadowOf(nm).getNotification("c", 0).smallIcon.resId)
        assertSame("unrelated stacked summary must not be reposted", mailSummaryBefore, shadowOf(nm).getNotification(Tray.GROUP + "mail", Tray.SUMMARY_ID))

        // Updating or clearing topic_status_icons redraws the already-shown tray notifications.
        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{"infra":"alert"}}""")) }
        onIo {}
        assertEquals(R.drawable.ic_stat_alert, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
        assertEquals(R.drawable.ic_stat_alert, shadowOf(nm).getNotification(Tray.GROUP + "infra", Tray.SUMMARY_ID).smallIcon.resId)
        assertSame("unrelated stacked summary must not be reposted on update", mailSummaryBefore, shadowOf(nm).getNotification(Tray.GROUP + "mail", Tray.SUMMARY_ID))

        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{}}""")) }
        onIo {}
        assertEquals(emptyMap<String, String>(), app.topicStatusIcons.value)
        assertEquals(R.drawable.ic_stat_clrd, shadowOf(nm).getNotification("a", 0).smallIcon.resId)
        assertSame("unrelated stacked summary must not be reposted on clear", mailSummaryBefore, shadowOf(nm).getNotification(Tray.GROUP + "mail", Tray.SUMMARY_ID))
    }

    @Test fun iconChangeKeepsUnrelatedVisibleNotificationsPastRebuildCutoff() {
        app.stack = false
        val png = onePxPng()
        val iconFetches = CopyOnWriteArrayList<String>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.bare == "/icon.png" -> {
                    iconFetches += request.bare
                    MockResponse().setResponseCode(200).addHeader("Content-Type", "image/png").setBody(Buffer().write(png))
                }
                request.method == "PUT" && request.bare == "/api/v1/topics/infra" ->
                    MockResponse().setBody("""{"topic":"infra","status_icon":"alert"}""")
                else -> MockResponse().setBody("{}")
            }
        }
        val others = (0 until 40).map { i -> row("o$i", "other", createdAt = (i + 1).toLong()) }
        val infra = row("i1", "infra", createdAt = 100L)
        val all = others + infra
        // Post all 41 visible rows, then store an uncached large icon on "infra" in Room to simulate cache eviction.
        all.forEach { app.tray.apply(TrayStep.Show(it, silent = true)) }
        onIo { app.db.dao().applyAll(others + infra.copy(icon = server.url("/icon.png").toString()), 1) }
        assertEquals(41, nm.activeNotifications.count { it.id == 0 })
        assertNotNull(shadowOf(nm).getNotification("o0", 0))

        // Settings push changes only "infra": even with a cache miss on its large icon, no refetch/redraw happens and all 41 stay visible.
        onIo { app.saveSettings(JSONObject("""{"topic_status_icons":{"infra":"server"}}""")) }
        onIo {}
        drainImagesAndIo()
        assertEquals(R.drawable.ic_stat_server, shadowOf(nm).getNotification("i1", 0).smallIcon.resId)
        assertEquals(emptyList<String>(), iconFetches)
        assertEquals(41, nm.activeNotifications.count { it.id == 0 })
        assertNotNull("oldest unrelated notification must stay visible", shadowOf(nm).getNotification("o0", 0))
        assertEquals(R.drawable.ic_stat_clrd, shadowOf(nm).getNotification("o0", 0).smallIcon.resId)

        // Local picker save also updates the small icon in place without fetching images or cancelling unrelated rows.
        assertNull(onIo { app.saveTopicStatusIcon("infra", "alert") })
        drainImagesAndIo()
        assertEquals(R.drawable.ic_stat_alert, shadowOf(nm).getNotification("i1", 0).smallIcon.resId)
        assertEquals(emptyList<String>(), iconFetches)
        assertEquals(41, nm.activeNotifications.count { it.id == 0 })
        assertNotNull("oldest unrelated notification must stay visible after picker save", shadowOf(nm).getNotification("o0", 0))
    }

    @Test fun serverTopicWithNoLocalRowsCanBePickedInSettings() {
        val puts = CopyOnWriteArrayList<Pair<String, String>>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "GET" && request.bare == "/api/v1/topics" ->
                    MockResponse().setBody("""{"topics":[{"topic":"backups","open":0,"icon":""}]}""")
                request.method == "PUT" && request.bare == "/api/v1/topics/backups" -> {
                    puts += request.bare to request.body.readUtf8()
                    MockResponse().setBody("""{"topic":"backups","status_icon":"mail"}""")
                }
                else -> MockResponse().setBody("{}")
            }
        }
        rule.setContent { SettingsScreen(app, null, 0) {} }
        rule.waitUntil(5_000) { rule.onAllNodesWithText("backups").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("backups").performScrollTo().performClick()
        rule.waitUntil(5_000) { rule.onAllNodesWithText("Mail").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("Mail").performScrollTo().performClick()
        rule.waitUntil(5_000) { puts.isNotEmpty() }
        onIo {}
        assertEquals("/api/v1/topics/backups", puts.single().first)
        assertEquals("""{"status_icon":"mail"}""", puts.single().second)
        assertEquals(mapOf("backups" to "mail"), app.topicStatusIcons.value)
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
