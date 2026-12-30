package me.itsjustin.clrd

import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.graphics.Bitmap
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.Gravity
import android.view.ViewGroup
import android.webkit.ClientCertRequest
import android.webkit.CookieManager
import android.webkit.RenderProcessGoneDetail
import android.webkit.ServiceWorkerClient
import android.webkit.ServiceWorkerController
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebStorage
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.ProgressBar
import android.widget.Toast
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Cookie
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import org.json.JSONObject
import java.io.IOException
import java.lang.ref.WeakReference

private const val COOKIE = "clrd_session"

/** Set while the web view may hold something of a server's pages. */
internal const val KEPT = "admin_web_kept"

/** Set from when that must go until it is gone, so a clear that failed runs before the next page loads. */
internal const val OWED = "admin_web_owed"

/**
 * True when [url] is a page of the server saved as [base]: the same scheme, host and port, no user name in it,
 * and under the server's own path when it has one. Anything that does not parse as http or https is not.
 */
internal fun isOurs(base: HttpUrl, url: String): Boolean {
    val u = url.toHttpUrlOrNull() ?: return false
    val root = base.encodedPath.trimEnd('/')
    return u.scheme == base.scheme && u.host == base.host && u.port == base.port &&
        u.encodedUsername.isEmpty() && u.encodedPassword.isEmpty() &&
        (u.encodedPath == root || u.encodedPath.startsWith("$root/"))
}

private fun sessionUrl(base: HttpUrl) = base.newBuilder().addPathSegments("api/v1/session").build()

/**
 * Asks the server for a browser session under this phone's token and returns it as the Set-Cookie line for the
 * web view. The line is built here, not passed on: no Domain, so it goes to this host only; no expiry; HttpOnly.
 * [http] must not follow redirects, as the token is in the body.
 */
internal fun webSession(http: OkHttpClient, base: HttpUrl, token: String, name: String, install: String): String {
    val body = JSONObject().put("token", token).put("name", name).put("install", install).toString()
    val req = Request.Builder().url(sessionUrl(base)).post(body.toRequestBody("application/json".toMediaType())).build()
    return http.newCall(req).execute().use { r ->
        if (!r.isSuccessful) throw HttpError(r.code, runCatching { JSONObject(r.body?.string().orEmpty()).optString("error") }.getOrDefault(""))
        val c = Cookie.parseAll(base, r.headers).firstOrNull { it.name == COOKIE && it.value.isNotEmpty() } ?: throw IOException("no session in the answer")
        "$COOKIE=${c.value}; Path=${c.path}; HttpOnly; SameSite=Lax" + if (base.isHttps) "; Secure" else ""
    }
}

/**
 * Keeps the inbox's service worker from installing: its script is not found here. With it, the worker fetches the
 * pages itself, and the web view is then never told of a 401.
 */
internal object NoWorker : ServiceWorkerClient() {
    override fun shouldInterceptRequest(r: WebResourceRequest) =
        WebResourceResponse("text/plain", "utf-8", 404, "Not Found", emptyMap(), null)
}

/**
 * The server's own web pages in the app (#1111), for the admin screens the app has no native version of. Off until
 * the Admin screens switch is on. It follows the desktop app (docs/SPEC.md section 8.1): the page gets a session,
 * never the token, and there is no JavaScript bridge. The session ends when the screen closes, and the screen closes
 * when the switch goes off or the server or token changes.
 */
class AdminActivity : Activity() {
    private lateinit var app: App
    private lateinit var acct: Account
    private lateinit var base: HttpUrl
    private lateinit var http: OkHttpClient
    private var gen = 0
    private var session: String? = null
    private var web: WebView? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        app = App.of(this)
        acct = app.shown.value
        var token = ""
        val url = synchronized(acct.configLock) {
            gen = acct.configGen
            token = acct.token
            acct.serverUrl.toHttpUrlOrNull()
        }
        showing.get()?.finish()
        if (url == null || token.isEmpty() || stale()) return finish()
        base = url
        http = acct.http.newBuilder().followRedirects(false).followSslRedirects(false).build()
        showing = WeakReference(this)
        // Android 15 draws under the bars and the keyboard; the frame keeps the page clear of both.
        val frame = FrameLayout(this).apply { fitsSystemWindows = true }
        frame.addView(ProgressBar(this), FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))
        setContentView(frame)
        app.io.execute {
            val made = runCatching { webSession(http, base, token, deviceName(this), installId(app, base.toString())) }
            runOnUiThread {
                session = made.getOrNull()
                if (isFinishing || isDestroyed) signOut()
                else if (stale()) finish()
                else made.fold({ open(frame, it) }, { fail(it) })
            }
        }
    }

    private fun stale() = !app.adminWeb || app.shown.value !== acct || acct.removed || acct.configGen != gen

    private fun fail(e: Throwable) = close(getString(R.string.admin_web_failed, e.message.orEmpty()))

    private fun close(why: String) {
        if (!isFinishing) Toast.makeText(this, why, Toast.LENGTH_LONG).show()
        finish()
    }

    @SuppressLint("SetJavaScriptEnabled") // only this server's own pages load here, and they get no native bridge
    private fun open(frame: FrameLayout, line: String) {
        try { // a phone can have its WebView missing or turned off
            ServiceWorkerController.getInstance().setServiceWorkerClient(NoWorker)
            val w = WebView(this)
            web = w
            if (app.prefs.getBoolean(OWED, false)) clear(app).getOrThrow()
            w.settings.apply {
                javaScriptEnabled = true
                domStorageEnabled = true
                allowFileAccess = false
                allowContentAccess = false
                safeBrowsingEnabled = false // it asks Google about addresses, and only this server's pages load here
            }
            w.webViewClient = Pages()
            app.prefs.edit().putBoolean(KEPT, true).apply()
            w.webChromeClient = WebChromeClient() // without one, the page's own "are you sure" boxes answer no
            val jar = CookieManager.getInstance()
            jar.removeAllCookies { // one jar for the whole app: nothing of another server, or of a killed process
                // It answers later: a screen closed since then has cleaned up, and must not get its cookie back.
                if (isFinishing || isDestroyed) return@removeAllCookies
                if (stale()) return@removeAllCookies finish()
                jar.setCookie(base.toString(), line) { ok ->
                    if (isFinishing || isDestroyed) return@setCookie
                    if (!ok) return@setCookie fail(IOException("no cookie"))
                    frame.removeAllViews()
                    frame.addView(w)
                    w.loadUrl(base.newBuilder().addPathSegments("app/settings").build().toString())
                }
            }
        } catch (e: Exception) { fail(e) }
    }

    override fun onResume() {
        super.onResume()
        if (stale()) finish()
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        val w = web
        if (w?.canGoBack() == true) w.goBack() else finish()
    }

    override fun finish() {
        signOut()
        super.finish()
    }

    override fun onDestroy() {
        signOut()
        dropWeb()
        super.onDestroy()
    }

    /** Ends the web view and what it is still loading. Not from inside one of its own callbacks. */
    private fun dropWeb() {
        val w = web ?: return
        web = null
        (w.parent as? ViewGroup)?.removeView(w)
        w.destroy()
    }

    /** Ends the session on the server and takes its cookie out of the web view. A newer screen's cookie is left alone. */
    private fun signOut() {
        val line = session ?: return
        session = null
        if (showing.get() === this) clear(null)
        endSession(acct, http, Request.Builder().url(sessionUrl(base)).header("Cookie", line.substringBefore(';')).delete().build())
    }

    private inner class Pages : WebViewClient() {
        override fun shouldOverrideUrlLoading(v: WebView, r: WebResourceRequest): Boolean {
            if (stale()) finish()
            else if (isOurs(base, r.url.toString())) return false
            else if (r.isForMainFrame && (r.url.scheme == "https" || r.url.scheme == "http"))
                runCatching { startActivity(Intent(Intent.ACTION_VIEW, r.url).addCategory(Intent.CATEGORY_BROWSABLE)) }
            return true
        }

        /** The check above is not asked about a form post, so one that leaves the server ends here. */
        override fun onPageStarted(v: WebView, url: String, icon: Bitmap?) {
            if (stale() || !isOurs(base, url)) {
                v.stopLoading()
                finish()
            }
        }

        /** The session is gone (unlinked or revoked): the server answers with its sign-in page, which must not ask for a token here. */
        override fun onReceivedHttpError(v: WebView, r: WebResourceRequest, e: WebResourceResponse) {
            if (r.isForMainFrame && e.statusCode == 401) close(getString(R.string.admin_web_ended))
        }

        /** The certificate picked in Settings (#152), for the host and port it was picked for and nothing else. */
        override fun onReceivedClientCertRequest(v: WebView, r: ClientCertRequest) {
            val (alias, at) = acct.certOffer() ?: return r.ignore()
            if (!r.host.equals(at.first, true) || r.port != at.second) return r.ignore()
            app.io.execute {
                val key = acct.certKey(alias)
                runOnUiThread { // where the web view wants its answer; by now the screen can be closed or the pick changed
                    if (key == null || isFinishing || isDestroyed || stale() || acct.certOffer() != alias to at) r.ignore()
                    else r.proceed(key.first, key.second)
                }
            }
        }

        override fun onRenderProcessGone(v: WebView, d: RenderProcessGoneDetail): Boolean {
            finish()
            return true // handled: the default closes the whole app
        }
    }

    companion object {
        private val main = Handler(Looper.getMainLooper())

        /** The screen that is open. One at a time, as all share one cookie jar. */
        @Volatile private var showing = WeakReference<AdminActivity>(null)

        /** The switch goes off, or the server or token changes: close the screen and forget what its pages kept. Any thread. */
        fun end(app: App) {
            main.post {
                showing.get()?.apply { finish(); dropWeb() } // first, so nothing it still loads lands in the cleared cache
                if (app.prefs.getBoolean(KEPT, false)) {
                    app.prefs.edit().putBoolean(OWED, true).apply()
                    clear(app)
                }
            }
        }

        /** Takes out the session cookie, and with [app] everything the pages kept, the disk cache too. */
        private fun clear(app: App?) = runCatching { // a phone can have its WebView missing or turned off
            CookieManager.getInstance().removeAllCookies(null)
            WebView.clearClientCertPreferences(null)
            if (app != null) {
                WebStorage.getInstance().deleteAllData()
                WebView(app).apply { clearCache(true); destroy() } // one cache for the whole app, which only a web view can clear
                app.prefs.edit().remove(KEPT).remove(OWED).apply()
            }
        }

        /**
         * Ends a session on the server. Anything but its 204 is tried again, after 5 seconds and then up to 15 minutes
         * apart, for a day (sleep counts) and for as long as the app runs. The cookie is never written to a file to go on
         * after that. Once the server is removed there is no other try, as each one can offer its client certificate.
         */
        private fun endSession(acct: Account, http: OkHttpClient, req: Request, until: Long = SystemClock.elapsedRealtime() + 86_400_000L, tries: Int = 0) {
            fun over() = acct.removed || SystemClock.elapsedRealtime() > until
            http.newCall(req).enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    if (!over()) main.postDelayed({ if (!over()) endSession(acct, http, req, until, tries + 1) }, minOf(5_000L shl minOf(tries, 8), 900_000L))
                }

                override fun onResponse(call: Call, response: Response) {
                    response.close()
                    if (response.code != 204) onFailure(call, IOException())
                }
            })
        }
    }
}
