package me.itsjustin.clrd

import android.app.DatePickerDialog
import android.app.TimePickerDialog
import android.content.Context
import android.text.format.DateFormat
import android.widget.Toast
import androidx.compose.runtime.Composable
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import java.time.LocalDate
import java.time.ZonedDateTime

internal fun snoozeAt(now: ZonedDateTime, tomorrow: Boolean): ZonedDateTime? =
    now.toLocalDate().plusDays(if (tomorrow) 1L else 0L)
        .atTime(if (tomorrow) 9 else 20, 0).atZone(now.zone).takeIf { it > now }

// Use a duration so the existing offline queue can count down even without a connection.
internal fun untilBody(time: ZonedDateTime, now: Long): String? =
    (time.toInstant().toEpochMilli() - now).takeIf { it > 0 }?.let { Snooze.body("${it}ms") }

private fun chooseTime(ctx: Context, send: (ZonedDateTime) -> Unit) {
    val now = ZonedDateTime.now()
    DatePickerDialog(ctx, { _, y, m, d ->
        TimePickerDialog(ctx, { _, h, min ->
            send(LocalDate.of(y, m + 1, d).atTime(h, min).atZone(now.zone))
        }, now.hour, now.minute, DateFormat.is24HourFormat(ctx)).show()
    }, now.year, now.monthValue - 1, now.dayOfMonth).apply {
        datePicker.minDate = System.currentTimeMillis()
    }.show()
}

@Composable
internal fun laterTimes(account: Account, send: (String) -> Unit): List<Pair<String, () -> Unit>> {
    val ctx = LocalContext.current
    val generation = account.configGen
    val deliver = { at: ZonedDateTime? ->
        val body = at?.let { untilBody(it, System.currentTimeMillis()) }
        if (body == null) Toast.makeText(ctx, R.string.future_time, Toast.LENGTH_SHORT).show()
        else if (App.of(ctx).shown.value === account && account.configGen == generation) send(body)
    }
    val now = ZonedDateTime.now()
    return listOfNotNull(
        snoozeAt(now, false)?.let { stringResource(R.string.tonight) to { deliver(snoozeAt(ZonedDateTime.now(), false)) } },
        stringResource(R.string.tomorrow) to { deliver(snoozeAt(ZonedDateTime.now(), true)) },
        stringResource(R.string.custom_time) to { chooseTime(ctx, deliver) },
    )
}
