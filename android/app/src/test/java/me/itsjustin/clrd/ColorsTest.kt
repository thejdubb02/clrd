package me.itsjustin.clrd

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.io.File

class ColorsTest {
    @Test fun matchesSharedCasesIncludingSenderFallback() {
        val fixture = JSONObject(File("../../server/testdata/colorrules.json").readText())
        val a = fixture.getJSONArray("rules")
        val rules = List(a.length()) { a.getJSONObject(it) }
        val cases = fixture.getJSONArray("cases")
        repeat(cases.length()) { i ->
            val case = cases.getJSONObject(i)
            val n = Notif.fromJson(case.getJSONObject("n").put("id", "test"))
            val paint = matchPaint(n, rules)
            assertEquals(case.getString("style"), paint?.style.orEmpty())
            assertEquals(case.getString("color"), paint?.let { "#%06X".format(it.color.toArgb() and 0xffffff) }.orEmpty())
        }
    }

    @Test fun deviceChoiceWinsAndBadCustomFallsBack() {
        val s = JSONObject("""{"theme":"high-contrast","device_theme":"midnight"}""")
        assertEquals(Color.Black, palette(s, true).paper)
        s.put("device_theme", "custom")
        assertEquals(Color.White, palette(s, false).paper)
        s.put("theme_colors", JSONObject("""{"bg":"#010101","card":"#111111","text":"#FFFFFF","clear":"#44FFAA","urgent":"#FF9944","snooze":"#EEDD77"}"""))
        assertEquals(Color(0xff010101), palette(s, false).paper)
        s.getJSONObject("theme_colors").put("text", "blue")
        assertEquals(LightBrand, palette(s, false))
    }

    @Test fun solidCardHasReadableText() {
        assertEquals(Color.White, LightBrand.forCard(CardPaint(Color.Black, "solid")).ink)
        assertEquals(Color.Black, DarkBrand.forCard(CardPaint(Color.White, "solid")).ink)
    }
}
