package me.itsjustin.clrd

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.time.Instant
import java.time.OffsetDateTime
import java.text.DateFormat
import java.util.Date

internal const val SILENCES = "/api/v1/silences"

internal fun silenceBody(topic: String, duration: String): String =
    JSONObject().put("topic", topic.trim()).put("for", duration).toString()

internal fun Api.silences(): List<JSONObject> {
    val rows = JSONObject(get(SILENCES)).getJSONArray("silences")
    return List(rows.length()) { rows.getJSONObject(it) }
}

@Composable
internal fun SilenceDialog(account: Account, initial: String, close: () -> Unit) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var topic by remember { mutableStateOf(initial) }
    var duration by remember { mutableStateOf("1h") }
    var rows by remember { mutableStateOf(emptyList<JSONObject>()) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val api = remember(account, account.configGen) { account.api() }
    fun refresh(change: (() -> Unit)? = null) {
        if (busy) return
        busy = true
        error = null
        scope.launch {
            try {
                withContext(Dispatchers.IO) { change?.invoke() }
                rows = withContext(Dispatchers.IO) { api.silences() }
            } catch (e: java.io.IOException) {
                error = refusal(ctx, e)
            } catch (e: org.json.JSONException) {
                error = ctx.getString(R.string.silence_unavailable)
            } finally {
                busy = false
            }
        }
    }
    LaunchedEffect(Unit) { refresh() }
    AlertDialog(onDismissRequest = close, title = { Text(stringResource(R.string.silences)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Text(stringResource(R.string.silence_explain))
                OutlinedTextField(topic, { topic = it }, singleLine = true, label = { Text(stringResource(R.string.send_topic)) })
                for (length in listOf("1h", "8h", "24h")) {
                    RadioRow(length == duration, { duration = length }) { Text(snoozeLabel(length)) }
                }
                TextButton(enabled = !busy && topic.isNotBlank(), onClick = {
                    val body = silenceBody(topic, duration)
                    refresh { api.post(SILENCES, body) }
                }) { Text(stringResource(R.string.silence_start)) }
                error?.let { Text(it, color = LocalBrand.current.signal) }
                if (rows.isEmpty() && !busy && error == null) Text(stringResource(R.string.silence_none))
                for (row in rows) {
                    val until = runCatching { OffsetDateTime.parse(row.getString("until")).toInstant() }.getOrNull() ?: continue
                    if (until <= Instant.now()) continue
                    val tag = row.optString("tag").takeIf { it.isNotEmpty() }?.let { "#$it" }.orEmpty()
                    Text(listOf(row.optString("topic"), tag, DateFormat.getDateTimeInstance().format(Date.from(until)))
                        .filter { it.isNotBlank() }.joinToString(" "), Modifier.fillMaxWidth())
                    val id = row.optString("id")
                    TextButton(enabled = !busy && id.isNotBlank(), onClick = {
                        refresh { api.delete("$SILENCES/${android.net.Uri.encode(id)}") }
                    }) { Text(stringResource(R.string.silence_end)) }
                }
            }
        },
        confirmButton = { TextButton(onClick = close) { Text(stringResource(R.string.select_done)) } })
}
