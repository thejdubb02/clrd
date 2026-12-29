package me.itsjustin.clrd

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.collectAsState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import java.util.concurrent.atomic.AtomicBoolean

/** Selecting several cards. [on] is null until something is selected, then whether this card is; [toggle] flips it. */
internal class Pick(val on: Boolean?, val toggle: () -> Unit)

/** A card's surface: a tap opens it and a long press selects it. While selecting, the whole card is one checkbox, so no link in it can be hit. */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun CardSurface(pick: Pick?, title: String, onClick: () -> Unit, paint: CardPaint? = null, content: @Composable () -> Unit) {
    val b = LocalBrand.current
    val shape = RoundedCornerShape(12.dp)
    val on = pick?.on
    Box {
        Surface(
            color = b.surface, shape = shape, border = if (on == true) BorderStroke(2.dp, b.ink) else BorderStroke(1.dp, b.line),
            modifier = if (on != null) Modifier.fillMaxWidth().clearAndSetSemantics {}
            else Modifier.fillMaxWidth().stepsIn().clip(shape).combinedClickable(
                onLongClickLabel = pick?.let { stringResource(R.string.select) }, onLongClick = pick?.toggle, onClick = onClick,
            ),
            content = {
                if (paint == null || paint.style == "solid" || paint.style == "tint") content()
                else Box(Modifier.fillMaxWidth().drawBehind {
                    if (paint.style == "gradient") {
                        drawRect(Brush.horizontalGradient(listOf(paint.color.over(b.surface, .35f), b.surface), endX = size.width * .75f))
                    } else {
                        val x = if (layoutDirection == LayoutDirection.Rtl) size.width - 2.dp.toPx() else 2.dp.toPx()
                        drawLine(paint.color, Offset(x, 0f), Offset(x, size.height), 4.dp.toPx())
                    }
                }) { content() }
            },
        )
        if (on != null) Box(
            Modifier.matchParentSize().clip(shape).semantics { contentDescription = title }
                .toggleable(on, role = Role.Checkbox) { pick.toggle() },
        )
    }
}

/** The tick on a card while selecting. */
@Composable
internal fun PickMark(pick: Pick?) {
    val b = LocalBrand.current
    pick?.on?.let { Icon(Icons.Filled.CheckCircle, null, tint = if (it) b.ink else b.line, modifier = Modifier.padding(horizontal = 8.dp)) }
}

/**
 * What the selected [rows] can take, in place of the tabs. Copy and Share keep the selection, so Clear can follow.
 * An action skips the cards that cannot take it, and [say] tells how many it reached.
 */
@Composable
internal fun PickBar(
    app: App, a: Account, rows: List<Notif>, total: Int, tab: Tab, clear: (List<Notif>) -> Unit,
    picks: () -> Set<String>, all: () -> Unit, done: () -> Unit, say: (String) -> Unit,
) {
    val b = LocalBrand.current
    val ctx = LocalContext.current
    val snooze by app.snooze.collectAsState()
    var busy by remember { mutableStateOf(false) }
    // A late answer leaves a selection alone once it ended or changed.
    val here = remember { AtomicBoolean(true) }
    val ids = picks()
    DisposableEffect(Unit) { onDispose { here.set(false) } }
    val end = { label: Int, reached: Int ->
        if (reached < rows.size) say(ctx.getString(R.string.selected_some, ctx.getString(label), reached, rows.size))
        if (here.get() && picks() == ids) done()
    }
    val act = { label: Int, some: List<Notif>, action: String, body: String ->
        if (some.isNotEmpty()) app.act(some.map { it.id }, action, App.VIA_APP_BULK, body)
        end(label, some.size)
    }
    val mark = { kind: String? ->
        val some = if (kind == null) rows.filter { it.markBy(app.markId.value) != null } else rows
        busy = true
        markAll(a, some, kind, app.markId.value, ctx.getString(R.string.mark_no_connection)) { n, err ->
            busy = false
            if (n > 0 || err == null) end(if (kind == null) R.string.mark_remove else R.string.select_mark, n) else say(ctx.getString(R.string.mark_failed, err))
        }
    }
    Surface(color = b.surface, border = BorderStroke(1.dp, b.line)) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(stringResource(R.string.selected, rows.size), color = b.ink, fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f).padding(start = 12.dp))
                if (rows.size < total) Act(R.string.select_all, run = all)
                Act(R.string.select_done, run = done)
            }
            Row(Modifier.horizontalScroll(rememberScrollState())) {
                if (tab == Tab.Cleared) Act(R.string.restore) { act(R.string.restore, rows, "reopen", "{}") }
                else {
                    Act(R.string.clear, b.clear) { clear(rows); done() }
                    if (tab == Tab.Inbox) Menu(R.string.tray_snooze, snooze.times.map { t ->
                        snoozeLabel(t) to { act(R.string.tray_snooze, rows.filter { !it.retainedRecovery }, "snooze", Snooze.body(t)) }
                    } + laterTimes(a) { body ->
                        act(R.string.tray_snooze, rows.filter { !it.retainedRecovery }, "snooze", body)
                    })
                }
                Act(R.string.copy) { runCatching { copy(ctx, "", Notif.copyAll(rows)) }.onFailure { say(it.toString()) } } // too much text for the clipboard throws
                if (tab != Tab.Cleared) Act(R.string.ack) { act(R.string.ack, rows.filter { it.state == Notif.ACTIVE }, "ack", "{}") }
                Menu(R.string.select_mark, listOf(
                    stringResource(R.string.mark_seen) to { mark("seen") },
                    stringResource(R.string.mark_actioned) to { mark("actioned") },
                    stringResource(R.string.mark_remove) to { mark(null) },
                ), !busy)
                Act(R.string.share) { share(ctx, "", Notif.copyAll(rows)) }
            }
        }
    }
}

/** Marks [rows] one after another, each keeping the note and link this phone put on it. A refused card is skipped; [offline] ends it. [end] gets how many took it and the last error. */
internal fun markAll(a: Account, rows: List<Notif>, kind: String?, me: String, offline: String, n: Int = 0, last: String? = null, end: (Int, String?) -> Unit) {
    val row = rows.firstOrNull() ?: return end(n, last)
    val mine = row.markBy(me)
    a.mark(row.id, kind, mine?.optString("note").orEmpty(), mine?.optString("link").orEmpty()) { err ->
        if (err == offline) end(n, err) else markAll(a, rows.drop(1), kind, me, offline, if (err == null) n + 1 else n, err ?: last, end)
    }
}

@Composable
private fun Act(label: Int, color: Color = LocalBrand.current.ink, on: Boolean = true, run: () -> Unit) =
    TextButton(onClick = run, enabled = on) { Text(stringResource(label), color = color, fontWeight = FontWeight.SemiBold, maxLines = 1) }

@Composable
private fun Menu(label: Int, items: List<Pair<String, () -> Unit>>, on: Boolean = true) {
    var open by remember { mutableStateOf(false) }
    Box {
        Act(label, on = on) { open = true }
        DropdownMenu(open, { open = false }) {
            items.forEach { (text, run) -> DropdownMenuItem(text = { Text(text) }, onClick = { open = false; run() }) }
        }
    }
}
