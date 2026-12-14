package me.itsjustin.clrd

import androidx.compose.ui.test.junit4.ComposeContentTestRule
import androidx.compose.ui.test.onAllNodesWithText

/** Room refuses the main thread, which is the Robolectric test thread. */
internal fun <T> bg(f: () -> T): T {
    var r: Result<T>? = null
    Thread { r = runCatching(f) }.apply { start(); join(60_000) } // the first Room open in a JVM is slow on CI
    return checkNotNull(r) { "background step still running after 60 s" }.getOrThrow()
}

/** About checks the version on its own thread. Wait for the mock server fallback before search hides it. */
internal fun ComposeContentTestRule.awaitVersionCheck(app: App) {
    val offline = app.getString(R.string.about_server_unreached)
    waitUntil(5_000) { onAllNodesWithText(offline).fetchSemanticsNodes().isNotEmpty() }
}
