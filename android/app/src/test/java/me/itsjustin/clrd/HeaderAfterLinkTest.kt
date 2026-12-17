package me.itsjustin.clrd

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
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

    @Test fun headerLeavesNotSetUpAfterALinkEvenBeforeItConnects() {
        rule.setContent { Home(app, null, 0, 0) {} }
        app.io.submit { app.saveTo("https://a.example", "tok") }.get(10, TimeUnit.SECONDS)
        rule.waitForIdle() // the status stays Offline: no sync service runs here
        rule.onNodeWithText(app.getString(R.string.status_offline)).assertExists()
    }

    @Test fun sendIsOffOutOfTheBox() {
        app.io.submit { app.saveTo("https://a.example", "tok") }.get(10, TimeUnit.SECONDS)
        rule.setContent { Home(app, null, 0, 0) {} }
        rule.onNodeWithText(app.getString(R.string.tab_inbox)).performClick()
        rule.onNodeWithContentDescription(app.getString(R.string.send_title)).assertDoesNotExist()
    }

    @Test fun sendShowsAfterALinkWhileTheInboxIsOpen() {
        app.sendButton = true // a Settings toggle, off out of the box
        rule.setContent { Home(app, null, 0, 0) {} }
        rule.onNodeWithText(app.getString(R.string.tab_inbox)).performClick()
        rule.onNodeWithContentDescription(app.getString(R.string.send_title)).assertDoesNotExist()
        app.io.submit { app.saveTo("https://a.example", "tok") }.get(10, TimeUnit.SECONDS)
        rule.waitForIdle()
        rule.onNodeWithContentDescription(app.getString(R.string.send_title)).assertExists()
    }
}
