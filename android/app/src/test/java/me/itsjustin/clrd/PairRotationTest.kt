package me.itsjustin.clrd

import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PairRotationTest {
    @Test fun rotationKeepsTheWaitingLinkUntilTheScreenFinishes() {
        val activity = Robolectric.buildActivity(MainActivity::class.java).setup()
        val waiting = PairUi.Waiting(LinkCode("https://example.org", "test-code"), "1234")
        val state = activity.get().pair
        state.value = waiting

        activity.recreate()
        assertSame(waiting, activity.get().pair.value)
        activity.pause().stop().destroy()
        assertNull(state.value)
    }
}
