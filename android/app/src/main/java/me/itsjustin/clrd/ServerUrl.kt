package me.itsjustin.clrd

import java.net.URI
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

// The Server URL field starts as "https://", so a pasted link lands after that prefill.

private val PREFILL_THEN_URL = Regex("^https?://\\s*(?=https?://)", RegexOption.IGNORE_CASE)

/** While typing: a URL pasted right after the prefill replaces it. A URL deeper in the text (a query value) is left alone. */
fun pastedUrl(text: String): String = text.replaceFirst(PREFILL_THEN_URL, "")

// ponytail: a mount path that itself contains one of these names is cut short; type the address by hand then.
// First path segments that belong to the server's own pages, never to where it is mounted.
private val ROUTES = setOf("setup", "app", "api", "docs", "download", "healthz")

/** On save: the server address from whatever was typed or pasted, such as a setup link or an inbox page. */
fun serverAddress(input: String): String {
    var s = pastedUrl(input.trim())
    if (!s.contains("://")) s = "https://$s"
    val u = runCatching { URI(s) }.getOrNull()
    if (u?.host == null) return s.trimEnd('/')
    val port = if (u.port == -1) "" else ":${u.port}"
    val mount = u.rawPath.orEmpty().split('/').filter { it.isNotEmpty() }.takeWhile { it !in ROUTES }
    return "${u.scheme.lowercase()}://${u.host.lowercase()}$port" + mount.joinToString("") { "/$it" }
}

/**
 * A blank address disables local routing. A bare host means https; plain http only when typed (#1057),
 * since every reconnect then sends the token unencrypted to whatever answers there.
 */
internal fun localServerAddress(input: String): String? {
    val text = input.trim()
    if (text.isEmpty()) return ""
    val raw = if ("://" in text) text else "https://$text"
    val uri = runCatching { URI(raw) }.getOrNull() ?: return null
    if (uri.scheme?.lowercase().let { it != "https" && it != "http" } || uri.host == null || uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null) return null
    return raw.toHttpUrlOrNull()?.toString()?.trimEnd('/')
}
