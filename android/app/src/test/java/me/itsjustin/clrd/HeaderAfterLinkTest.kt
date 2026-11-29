package me.itsjustin.clrd

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.test.core.app.ApplicationProvider
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #1002: the header follows a link at once, not only after the app restarts. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class HeaderAfterLinkTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<App>()

    @Test fun headerSaysInSyncAfterALink() {
        rule.setContent { Home(app, null, 0, 0) {} }
        rule.onNodeWithText(app.getString(R.string.status_not_set_up)).assertExists()
        app.io.submit { app.saveTo("https://a.example", "tok") }.get(10, TimeUnit.SECONDS)
        app.account.status.value = SyncClient.Status.CONNECTED
        rule.waitForIdle()
        rule.onNodeWithText(app.getString(R.string.status_in_sync)).assertExists()
    }
}
