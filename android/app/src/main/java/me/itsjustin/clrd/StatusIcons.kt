package me.itsjustin.clrd

import org.json.JSONObject

/**
 * Built-in monochrome status bar small icons (#1056). Android small icons must be monochrome
 * drawables, so each topic picks from this fixed set ("" for the default clrd mark). An unknown
 * name falls back to the clrd mark. Pure, so it is unit tested on the JVM.
 */
object StatusIcons {
    const val DEFAULT = ""
    val NAMES = listOf("alert", "bell", "bolt", "calendar", "chat", "check", "code", "home", "mail", "money", "server", "shield")
    val ALL = listOf(DEFAULT) + NAMES

    fun known(name: String?): String = name?.takeIf { it in NAMES } ?: DEFAULT

    fun drawable(name: String?): Int = when (known(name)) {
        "alert" -> R.drawable.ic_stat_alert
        "bell" -> R.drawable.ic_stat_bell
        "bolt" -> R.drawable.ic_stat_bolt
        "calendar" -> R.drawable.ic_stat_calendar
        "chat" -> R.drawable.ic_stat_chat
        "check" -> R.drawable.ic_stat_check
        "code" -> R.drawable.ic_stat_code
        "home" -> R.drawable.ic_stat_home
        "mail" -> R.drawable.ic_stat_mail
        "money" -> R.drawable.ic_stat_money
        "server" -> R.drawable.ic_stat_server
        "shield" -> R.drawable.ic_stat_shield
        else -> R.drawable.ic_stat_clrd
    }

    fun label(name: String?): Int = when (known(name)) {
        "alert" -> R.string.status_icon_alert
        "bell" -> R.string.status_icon_bell
        "bolt" -> R.string.status_icon_bolt
        "calendar" -> R.string.status_icon_calendar
        "chat" -> R.string.status_icon_chat
        "check" -> R.string.status_icon_check
        "code" -> R.string.status_icon_code
        "home" -> R.string.status_icon_home
        "mail" -> R.string.status_icon_mail
        "money" -> R.string.status_icon_money
        "server" -> R.string.status_icon_server
        "shield" -> R.string.status_icon_shield
        else -> R.string.status_icon_default
    }

    /** Parses `topic_status_icons` from a server `settings` object, dropping non-string or unknown entries. */
    fun parse(o: JSONObject?): Map<String, String> =
        o?.keys()?.asSequence()?.mapNotNull { k ->
            val v = (o.opt(k) as? String)?.let(::known)
            if (v.isNullOrEmpty()) null else k to v
        }?.toMap().orEmpty()
}
