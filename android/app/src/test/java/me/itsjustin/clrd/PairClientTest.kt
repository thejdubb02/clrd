package me.itsjustin.clrd

import android.os.Looper
import androidx.compose.runtime.snapshots.Snapshot
import androidx.test.core.app.ApplicationProvider
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import java.util.concurrent.TimeUnit

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PairClientTest {
    @Test fun relinkingUsesTheClientFromTheMatchingServerSlot() {
        val app = ApplicationProvider.getApplicationContext<App>()
        MockWebServer().use { server ->
            server.enqueue(MockResponse().setResponseCode(410))
            server.start()
            val address = server.url("/").toString().trimEnd('/')
            val second = app.addAccount(address, "")
            val marked = OkHttpClient.Builder().addInterceptor { chain ->
                chain.proceed(chain.request().newBuilder().header("X-Test-Link-Client", "second").build())
            }.build()
            ReflectionHelpers.setField(second, "repicked", marked)
            val hold = PairHold()
            hold.claim(app, LinkCode(address, "test-code"))
            val request = requireNotNull(server.takeRequest(10, TimeUnit.SECONDS))
            assertEquals("second", request.getHeader("X-Test-Link-Client"))
            // The 410 ends the poll, and its thread then posts the outcome to the main looper.
            // Wait for that write and apply it: a state write left pending past this test keeps
            // every later Compose test from going idle.
            val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10)
            while (hold.state.value !is PairUi.Note && System.nanoTime() < deadline) {
                shadowOf(Looper.getMainLooper()).idle()
                Thread.sleep(10)
            }
            assertTrue(hold.state.value is PairUi.Note)
            Snapshot.sendApplyNotifications()
            shadowOf(Looper.getMainLooper()).idle() // run the follow-up it posted, or Robolectric drops it at teardown
        }
    }
}
