package me.itsjustin.clrd

import android.os.Looper
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PairRotationTest {
    @Test fun rotationKeepsTheWaitingLinkUntilTheScreenFinishes() {
        // Never made visible, so its screen is never composed: a composed MainActivity leaves every later
        // Compose test in the shared JVM stuck (#161, the same rule as BatteryPromptTest).
        val activity = Robolectric.buildActivity(MainActivity::class.java).create().start().resume()
        val waiting = PairUi.Waiting(LinkCode("https://example.org", "test-code"), "1234")
        val state = activity.get().pair
        state.value = waiting

        activity.recreate()
        assertSame(waiting, activity.get().pair.value)
        activity.pause().stop().destroy()
        shadowOf(Looper.getMainLooper()).idle()
        assertNull(state.value)
    }
}
