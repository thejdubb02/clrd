package me.itsjustin.clrd

import android.view.inputmethod.InputMethodManager
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.click
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.test.requestFocus
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/** #1000: a remote or keyboard moves through the Settings search, and only picking it opens the keyboard. */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class SettingsSearchFocusTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val keyboard get() = shadowOf(app.getSystemService(InputMethodManager::class.java)).isSoftInputVisible
    private val search get() = rule.onNodeWithTag("settings-search")

    private fun focused() {
        rule.setContent { SettingsScreen(app, null, 0) {} }
        search.requestFocus()
        rule.waitForIdle()
        search.assertIsFocused()
    }

    @Test fun focusAloneLeavesTheKeyboardShut() {
        focused()
        assertFalse(keyboard)
    }

    @Test fun downMovesOnFromTheSearch() {
        focused()
        search.performKeyInput { pressKey(Key.DirectionDown) }
        rule.waitForIdle()
        search.assertIsNotFocused()
    }

    @Test fun okOnTheSearchOpensTheKeyboard() {
        focused()
        search.performKeyInput { pressKey(Key.DirectionCenter) }
        rule.waitForIdle()
        assertTrue(keyboard)
    }

    @Test fun aTapOnTheSearchOpensTheKeyboard() {
        rule.setContent { SettingsScreen(app, null, 0) {} }
        search.performTouchInput { click() }
        rule.waitForIdle()
        assertTrue(keyboard)
    }

    @Test fun aScreenReaderTapOpensTheKeyboard() {
        rule.setContent { SettingsScreen(app, null, 0) {} }
        search.performClick() // the accessibility click action, as TalkBack sends it
        rule.waitForIdle()
        search.assertIsFocused()
        assertTrue(keyboard)
    }

    @Test fun okAgainReopensAKeyboardBackShut() {
        focused()
        search.performKeyInput { pressKey(Key.DirectionCenter) }
        rule.waitForIdle()
        app.getSystemService(InputMethodManager::class.java).hideSoftInputFromWindow(null, 0) // Back
        assertFalse(keyboard)
        search.performKeyInput { pressKey(Key.DirectionCenter) }
        rule.waitForIdle()
        assertTrue(keyboard)
    }

    @Test fun enterOnTheSearchOpensTheKeyboard() {
        focused()
        search.performKeyInput { pressKey(Key.Enter) }
        rule.waitForIdle()
        assertTrue(keyboard)
    }
}
