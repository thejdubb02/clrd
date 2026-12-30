package me.itsjustin.clrd

import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.luminance
import org.json.JSONObject

internal val LocalRules = staticCompositionLocalOf { emptyList<JSONObject>() }
internal class CardPaint(val color: Color, val style: String)

private val hex = Regex("#[0-9a-fA-F]{6}")
private fun color(value: String): Color? =
    if (hex.matches(value)) Color(value.drop(1).toInt(16) or 0xff000000.toInt()) else null

internal fun matchPaint(n: Notif, rules: List<JSONObject>): CardPaint? {
    for (r in rules) {
        val topic = r.optString("topic")
        val tag = r.optString("tag")
        val max = r.optInt("priority_max")
        if (topic.isNotEmpty() && topic != n.topic || tag.isNotEmpty() && tag !in n.tags.split(',') ||
            n.priority < r.optInt("priority_min") || max > 0 && n.priority > max ||
            !n.title.contains(r.optString("title"), true)) continue
        val c = color(r.optString("color")) ?: continue
        return CardPaint(c, when (val style = r.optString("style")) {
            "solid", "gradient", "tint" -> style
            else -> "bar"
        })
    }
    return color(n.color)?.let { CardPaint(it, "bar") }
}

internal fun Color.inkOn() = if (luminance() < 0.179f) Color.White else Color.Black
internal fun Color.over(base: Color, amount: Float) = copy(alpha = amount).compositeOver(base)
private fun Color.readable(bg: Color): Boolean {
    val a = luminance() + .05f
    val b = bg.luminance() + .05f
    return maxOf(a, b) >= minOf(a, b) * 4.5f
}

internal fun Brand.forCard(paint: CardPaint?): Brand {
    if (paint == null || paint.style == "bar") return this
    val bg = when (paint.style) {
        "solid" -> paint.color
        "tint" -> paint.color.over(surface, .14f)
        else -> paint.color.over(surface, .35f)
    }
    val text = if (ink.readable(bg)) ink else bg.inkOn()
    fun readable(c: Color) = if (c.readable(bg)) c else text
    return copy(surface = if (paint.style == "gradient") surface else bg, ink = text,
        body = readable(body), slate = readable(slate), line = text.over(bg, .35f))
}

internal fun Brand.stateChip(state: String): Pair<Color, Color> {
    if (!themed) return chip(state)
    val accent = when (state) {
        Notif.ACTIVE -> signal
        Notif.ACKNOWLEDGED -> ink
        Notif.RESOLVED -> clear
        Notif.SNOOZED -> snooze
        else -> return Color.Transparent to slate
    }
    val fill = accent.over(surface, .15f)
    return fill to if (accent.readable(fill)) accent else fill.inkOn()
}

// Cache only display fields, per account. A missing override on a fresh snapshot clears it.
internal fun displayJson(o: JSONObject): String {
    val saved = JSONObject()
    for (key in listOf("theme", "theme_colors", "device_theme", "color_rules")) saved.put(key, o.opt(key))
    return saved.toString()
}

internal fun palette(settings: JSONObject, dark: Boolean): Brand {
    val fallback = if (dark) DarkBrand else LightBrand
    val custom = settings.optJSONObject("theme_colors")
    val theme = settings.optString("device_theme").takeUnless { it.isBlank() || it == "custom" && custom == null }
        ?: settings.optString("theme")
    val colors = when (theme) {
        "high-contrast" -> if (dark) "121212 1b1b1b ffffff 55ffb2 ff9b58 ffd168" else "ffffff ffffff 000000 006444 ad3000 805300"
        "midnight" -> if (dark) "000000 101014 f5f3ee 3ddc97 f97316 f2c66d" else "edf1f8 ffffff 111b2e 007354 ad380b 87570f"
        "custom" -> null
        else -> return fallback
    }
    val values = colors?.split(' ')?.map { "#$it" } ?: listOf("bg", "card", "text", "clear", "urgent", "snooze").map {
        custom?.optString(it) ?: return fallback
    }
    val c = values.map { color(it) ?: return fallback }
    val (bg, card, text) = c
    if (!text.readable(bg) || !text.readable(card)) return fallback
    fun quiet(amount: Float) = text.over(bg, amount).takeIf { it.readable(bg) && it.readable(card) } ?: text
    return Brand(text, bg, card, text.over(bg, if (theme == "high-contrast") .65f else .12f),
        quiet(.60f), quiet(.85f), c[3], c[4], c[5],
        iconTile = if (bg.inkOn() == Color.White) LightBrand.paper else Color.Transparent, themed = true)
}
