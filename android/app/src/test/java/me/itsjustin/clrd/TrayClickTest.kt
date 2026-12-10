package me.itsjustin.clrd

import android.Manifest
import android.app.NotificationManager
import android.content.Intent
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class TrayClickTest {
    @Test fun onlyShortWebLinksOpenFromTheTray() {
        val app = ApplicationProvider.getApplicationContext<App>()
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val nm = app.getSystemService(NotificationManager::class.java)
        fun postedClick(url: String): Intent {
            val n = Notif("id", "topic", "T", "m", 3, "", null, "[]", Notif.ACTIVE, null, null, 1, System.currentTimeMillis(), 1)
            app.tray.reconcile(listOf(n.copy(click = url)), emptySet())
            return shadowOf(shadowOf(nm).getNotification("id", 0).contentIntent).savedIntent
        }
        for (bad in listOf("httpcustom://example.org", "https://", "https://example.org/" + "x".repeat(2048))) {
            assertEquals(MainActivity::class.java.name, postedClick(bad).component?.className)
        }
        val web = postedClick("HTTPS://example.org/")
        assertEquals("https://example.org/", web.dataString)
        assertTrue(Intent.CATEGORY_BROWSABLE in web.categories)
    }
}
