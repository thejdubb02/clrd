package me.itsjustin.clrd

import androidx.test.core.app.ApplicationProvider
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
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
            PairHold().claim(app, LinkCode(address, "test-code"))
            val request = requireNotNull(server.takeRequest(10, TimeUnit.SECONDS))
            assertEquals("second", request.getHeader("X-Test-Link-Client"))
        }
    }
}
