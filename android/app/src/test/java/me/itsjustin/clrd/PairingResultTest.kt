package me.itsjustin.clrd

import androidx.compose.runtime.mutableStateOf
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class PairingResultTest {
    @Test fun expiredClaimCannotReplaceAnotherAttemptEvenForTheSameLink() {
        val link = LinkCode("https://clrd.example", "code")
        val first = PairUi.Waiting(link, "1234")
        val second = PairUi.Waiting(link, "5678")
        val pair = mutableStateOf<PairUi?>(second)
        pair.finishLink(first, "expired")
        assertSame(second, pair.value)
        pair.finishLink(second, "denied")
        assertEquals("denied", (pair.value as PairUi.Note).text)
        pair.value = null
        pair.finishLink(second, "expired")
        assertNull(pair.value)
    }

    @Test fun closedInviteIgnoresLateResultsDuringTheNextRequest() {
        val hold = AgentHold()
        hold.open.value = true
        val first = hold.begin()
        hold.close()
        assertFalse(hold.sending.value)
        hold.open.value = true
        val second = hold.begin()
        hold.finish(first, JSONObject(), null)
        assertNull(hold.made.value)
        assertTrue(hold.sending.value)
        hold.finish(first, null, "old error")
        assertNull(hold.error.value)
        val current = JSONObject()
        hold.finish(second, current, null)
        assertSame(current, hold.made.value)
        assertFalse(hold.sending.value)
    }
}
