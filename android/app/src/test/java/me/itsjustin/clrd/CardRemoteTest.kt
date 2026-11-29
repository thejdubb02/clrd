package me.itsjustin.clrd

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.requiredWidth
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsFocused
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.assertIsNotFocused
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.test.requestFocus
import androidx.compose.ui.unit.dp
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** #1001: a remote, keyboard or switch reaches a card's buttons, and gets out to the next card. */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], qualifiers = "w800dp-h600dp") // room for the wide row on screen
class CardRemoteTest {
    @get:Rule val rule = createComposeRule()

    private fun n(id: String, title: String) = Notif(id, "t", title, "m", 3, "", null, "[]", Notif.ACTIVE, null, null, 1, 1, 1)
    private val first get() = rule.onNodeWithText("First")

    private fun cards() {
        rule.setContent {
            Column(Modifier.requiredWidth(700.dp)) { // wide: every button stays on the row
                Card(n("a", "First"), actions = listOf(CardAction("Ack", {}), CardAction("Snooze 1 hour", {}), CardAction("Clear", {}, strong = true)))
                Card(n("b", "Second"))
            }
        }
        first.requestFocus()
        rule.waitForIdle()
        first.assertIsFocused()
    }

    private fun press(k: Key, times: Int = 1) = repeat(times) {
        rule.onRoot().performKeyInput { pressKey(k) }
        rule.waitForIdle()
    }

    @Test fun rightStepsIntoTheCardAndOnToClear() {
        cards()
        press(Key.DirectionRight, 5) // More, Mark, Ack, Snooze, Clear
        rule.onNodeWithText("Clear").assertIsFocused()
    }

    @Test fun downStepsIntoTheCardThenOnToTheNextCard() {
        cards()
        press(Key.DirectionDown)
        first.assertIsNotFocused() // on one of its buttons, not past it
        rule.onNodeWithText("Second").assertIsNotFocused()
        press(Key.DirectionDown)
        rule.onNodeWithText("Second").assertIsFocused()
    }
}
