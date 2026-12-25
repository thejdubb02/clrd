package me.itsjustin.clrd

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.saveable.LocalSaveableStateRegistry
import androidx.compose.runtime.saveable.SaveableStateRegistry
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class SettingsTokenStateTest {
    @get:Rule val rule = createComposeRule()

    @Test fun serverTokenIsAbsentFromSavedState() {
        val app = ApplicationProvider.getApplicationContext<App>()
        app.token = "test-token-marker"
        val registry = SaveableStateRegistry(null) { true }
        rule.setContent {
            CompositionLocalProvider(LocalSaveableStateRegistry provides registry) {
                SettingsScreen(app, null, 0) {}
            }
        }
        rule.runOnIdle {
            val values = registry.performSave().values.flatten()
            assertFalse(values.any { it.toString().contains(app.token) })
        }
    }
}
