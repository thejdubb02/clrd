package me.itsjustin.clrd

import android.os.Looper
import androidx.compose.runtime.snapshots.Snapshot
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.ViewModelStoreOwner
import androidx.test.core.app.ApplicationProvider
import org.json.JSONObject
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class AgentInviteScopeTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val owner = object : ViewModelStoreOwner {
        override val viewModelStore = ViewModelStore()
    }

    @Test fun anInviteIsVisibleOnlyToItsOriginalServerSignIn() {
        val first = app.account
        val second = app.addAccount("https://second.example", "")
        val invite = agentInviteState(owner, first)
        invite.open.value = true
        invite.made.value = JSONObject().put("url", "https://first.example/agent?code=test")
        assertSame(invite, agentInviteState(owner, first))
        assertFalse(agentInviteState(owner, second).open.value)
        assertNull(agentInviteState(owner, second).made.value)

        first.configGen++
        assertFalse(agentInviteState(owner, first).open.value)
        assertNull(agentInviteState(owner, first).made.value)
        owner.viewModelStore.clear()
        // Apply the state writes above and run what they post, or Robolectric drops it at teardown and every later
        // Compose test in the JVM never goes idle (#161, #1069).
        Snapshot.sendApplyNotifications()
        shadowOf(Looper.getMainLooper()).idle()
    }
}
