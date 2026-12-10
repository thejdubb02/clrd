package me.itsjustin.clrd

import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class SettingsServerEditTest {
    @get:Rule val rule = createComposeRule()

    @Test fun incompleteAddressKeepsTheCurrentServerAndPendingActions() {
        val app = ApplicationProvider.getApplicationContext<App>()
        MockWebServer().use { server ->
            server.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest) = MockResponse().setResponseCode(401)
            }
            server.start()
            val original = server.url("/").toString().trimEnd('/')
            app.serverUrl = original
            app.token = "test-token"
            val pending = Pending(1, "existing", "dismiss")
            app.io.submit { app.db.dao().addPending(pending) }.get(10, TimeUnit.SECONDS)
            rule.setContent { SettingsScreen(app, null, 0) {} }
            rule.onNode(hasSetTextAction() and hasText(original)).performTextReplacement("https://")
            rule.onNodeWithText(app.getString(R.string.save_and_test)).performClick()
            assertEquals(listOf(pending), app.io.submit<List<Pending>> { app.db.dao().pending() }.get(10, TimeUnit.SECONDS))
            assertEquals(original, app.serverUrl)
        }
    }
}
