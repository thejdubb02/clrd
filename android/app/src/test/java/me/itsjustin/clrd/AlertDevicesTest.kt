package me.itsjustin.clrd

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], qualifiers = "w390dp-h844dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class AlertDevicesTest {
    @get:Rule val rule = createComposeRule()

    @Test fun sendToOneLinkedDeviceEvenWhenOffline() {
        val app = ApplicationProvider.getApplicationContext<App>()
        val sent = LinkedBlockingQueue<String>()
        MockWebServer().use { server ->
            server.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    if (request.bare == "/api/v1/devices?all=1") return MockResponse().setBody(
                        """{"devices":[{"id":"p","name":"Pocket","kind":"phone","connected":false},{"id":"b","name":"Desk","kind":"browser"}]}""")
                    if (request.bare == "/api/v1/notifications" && request.method == "POST") sent.add(request.body.readUtf8())
                    return MockResponse().setBody("{}")
                }
            }
            app.serverUrl = server.url("/").toString()
            app.token = "test"
            app.sendButton = true
            rule.setContent { ClrdTheme { Home(app, null, 0, 0) {} } }
            rule.onNodeWithContentDescription("Send a notification").performClick()
            rule.onNodeWithText("Topic").performTextReplacement("ci")
            rule.onNodeWithText("Message").performTextReplacement("Done")
            rule.waitUntil(5000) { rule.onAllNodesWithText("Pocket (phone)").fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText("Pocket (phone)").performScrollTo().performClick()
            rule.onNodeWithText("Send").performClick()
            val ids = JSONObject(checkNotNull(sent.poll(5, TimeUnit.SECONDS))).getJSONArray("devices")
            assertEquals(1, ids.length())
            assertEquals("p", ids.getString(0))
        }
    }
}
