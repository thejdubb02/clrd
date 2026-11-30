package me.itsjustin.clrd

import android.Manifest
import android.app.NotificationManager
import android.os.Looper
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #1004: this phone unlinked from its own Settings signs out here too: token, tray entries and sync go. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class UnlinkSelfTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val nm = app.getSystemService(NotificationManager::class.java)
    private val server = MockWebServer()

    @Before fun setUp() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
        app.io.submit { RoomStore(app, app.account).apply(listOf(row("a")), 1) }.get(10, TimeUnit.SECONDS)
    }

    @After fun tearDown() = server.shutdown()

    private fun row(id: String) = Notif(id, "t", "T", "m", 3, "", null, "[]", Notif.ACTIVE, null, null, 1, System.currentTimeMillis(), 1)
    private fun drain() {
        shadowOf(Looper.getMainLooper()).idle()
        app.io.submit {}.get(10, TimeUnit.SECONDS)
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test fun unlinkingThisPhoneSignsOutHere() {
        assertTrue(shadowOf(nm).getNotification("a", 0) != null)
        server.enqueue(MockResponse().setResponseCode(204))
        app.account.status.value = SyncClient.Status.AUTH_FAILED // the server closed the stream on the unlink before its answer came
        app.io.submit { app.unlink(app.account, JSONObject().put("this", true)) }.get(10, TimeUnit.SECONDS)
        drain()
        assertEquals(SyncClient.Status.OFFLINE, app.account.status.value) // so Settings never says it was unlinked elsewhere
        assertEquals("DELETE /api/v1/devices/this", server.takeRequest(5, TimeUnit.SECONDS)!!.let { "${it.method} ${it.bare}" })
        assertFalse(app.configured)
        assertEquals("", app.token)
        assertNull(shadowOf(nm).getNotification("a", 0))
        assertEquals(SyncService::class.java.name, shadowOf(app).nextStoppedService?.component?.className)
    }

    @Test fun unlinkingAnotherDeviceKeepsThisOneSignedIn() {
        server.enqueue(MockResponse().setResponseCode(204))
        app.io.submit { app.unlink(app.account, JSONObject().put("id", "other")) }.get(10, TimeUnit.SECONDS)
        drain()
        assertTrue(app.configured)
        assertTrue(shadowOf(nm).getNotification("a", 0) != null)
    }

    @Test fun aSignInSavedWhileQueuedIsNeitherRevokedNorRemoved() {
        server.enqueue(MockResponse().setResponseCode(204))
        val tapped = app.account.creds()
        app.io.submit { app.saveServer(server.url("/").toString(), "newer") }.get(10, TimeUnit.SECONDS)
        app.io.submit { app.unlink(app.account, JSONObject().put("this", true), tapped) }.get(10, TimeUnit.SECONDS)
        drain()
        assertEquals("Bearer tok", server.takeRequest(5, TimeUnit.SECONDS)!!.getHeader("Authorization"))
        assertEquals("newer", app.token)
    }

    /** The server ends the stream before its answer comes (#1007): what the screen sees meanwhile. */
    private fun streamClosesDuringTheDelete(code: Int): SyncClient.Status? {
        var during: SyncClient.Status? = null
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse {
                app.account.report(SyncClient.Status.AUTH_FAILED)
                during = app.account.status.value
                return MockResponse().setResponseCode(code)
            }
        }
        app.account.status.value = SyncClient.Status.CONNECTED
        app.io.submit { runCatching { app.unlink(app.account, JSONObject().put("this", true)) } }.get(10, TimeUnit.SECONDS)
        drain()
        return during
    }

    @Test fun noTokenRejectedWhileThisPhoneUnlinksItself() {
        val gen = app.account.configGen
        assertEquals(SyncClient.Status.CONNECTED, streamClosesDuringTheDelete(204))
        assertEquals(SyncClient.Status.OFFLINE, app.account.status.value)
        assertFalse(app.configured)
        app.account.report(SyncClient.Status.AUTH_FAILED, gen) // the stopped client's late word
        assertEquals(SyncClient.Status.OFFLINE, app.account.status.value)
        app.account.report(SyncClient.Status.AUTH_FAILED) // a later sign-in's rejection shows again
        assertEquals(SyncClient.Status.AUTH_FAILED, app.account.status.value)
    }

    @Test fun aFailedUnlinkShowsTheRejectionItHeldBack() {
        assertEquals(SyncClient.Status.CONNECTED, streamClosesDuringTheDelete(401))
        assertTrue(app.configured)
        assertEquals(SyncClient.Status.AUTH_FAILED, app.account.status.value)
    }

    @Test fun aFailedUnlinkKeepsThisPhoneSignedIn() {
        server.enqueue(MockResponse().setResponseCode(503))
        val failed = app.io.submit(java.util.concurrent.Callable { runCatching { app.unlink(app.account, JSONObject().put("this", true)) }.exceptionOrNull() }).get(10, TimeUnit.SECONDS)
        drain()
        assertTrue(failed != null)
        assertTrue(app.configured)
    }
}
