package me.itsjustin.clrd

import android.Manifest
import androidx.test.core.app.ApplicationProvider
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.concurrent.TimeUnit

/** #992: a queued action's answer that lands after a restart's new client saved newer rows never undoes them. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class LateAnswerTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val dao get() = app.db.dao()
    private val server = MockWebServer()

    @Before fun setUp() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
    }

    @After fun tearDown() = server.shutdown()

    private fun row(id: String, state: String, seq: Long) = Notif(id, "t", "T", "m", 3, "", null, "[]", state, null, null, 1, 1, seq)
    private fun json(id: String, state: String, seq: Long) =
        """{"id":"$id","topic":"t","title":"T","message":"m","priority":3,"tags":[],"actions":[],"state":"$state",
           "created_at":"2026-11-19T10:00:00Z","updated_at":"2026-11-19T10:00:00Z","seq":$seq}"""

    /** The Clear's answer (seq 5) comes back after the new client saved [meanwhile]; returns what the store holds. */
    private fun clearAnswersLate(meanwhile: () -> Unit): Notif? {
        val store = RoomStore(app)
        app.io.submit { store.apply(listOf(row("a", Notif.ACTIVE, 3)), 3); dao.addPending(Pending(notifId = "a", action = "dismiss")) }.get(10, TimeUnit.SECONDS)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                meanwhile()
                return MockResponse().setBody(json("a", Notif.DISMISSED, 5))
            }
        }
        app.io.submit { flushPending(store, app.account.api()) }.get(10, TimeUnit.SECONDS)
        return app.io.submit(java.util.concurrent.Callable { dao.get("a") }).get(10, TimeUnit.SECONDS)
    }

    @Test fun anOlderAnswerKeepsTheNewerRow() {
        val now = clearAnswersLate { RoomStore(app).apply(listOf(row("a", Notif.ACTIVE, 7)), 7) } // reopened elsewhere, after the Clear
        assertEquals(Notif.ACTIVE, now!!.state)
        assertEquals(7L, now.seq)
    }

    @Test fun anOlderAnswerDoesNotBringBackARowAResetDropped() {
        assertNull(clearAnswersLate { RoomStore(app).replaceAll(emptyList(), 7, "") }) // the new client's reload no longer has it
    }

    @Test fun anAnswerFromTheOldDatabaseIsIgnoredEvenWithAHigherSequence() {
        assertNull(clearAnswersLate { RoomStore(app).replaceAll(emptyList(), 2, "replacement") })
    }

    @Test fun aNewerAnswerIsSaved() {
        assertEquals(Notif.DISMISSED, clearAnswersLate {}!!.state)
    }
}
