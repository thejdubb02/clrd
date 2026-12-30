package me.itsjustin.clrd

import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import android.security.KeyChain
import android.view.View
import android.view.ViewGroup
import android.webkit.ClientCertRequest
import android.webkit.CookieManager
import android.webkit.RoboCookieManager
import android.webkit.ServiceWorkerClient
import android.webkit.ServiceWorkerController
import android.webkit.ValueCallback
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import androidx.test.core.app.ApplicationProvider
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.android.controller.ActivityController
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowSystemClock
import org.robolectric.shadows.ShadowWebView
import java.io.IOException
import java.security.KeyPairGenerator
import java.security.Principal
import java.security.PrivateKey
import java.security.cert.X509Certificate
import java.time.Duration
import java.util.concurrent.TimeUnit

/** Robolectric has no service worker controller of its own. This one remembers the client it was given. */
@Implements(ServiceWorkerController::class)
class WorkerControllerShadow {
    companion object {
        var client: ServiceWorkerClient? = null

        @JvmStatic @Implementation fun getInstance(): ServiceWorkerController = object : ServiceWorkerController() {
            override fun getServiceWorkerWebSettings() = throw UnsupportedOperationException()
            override fun setServiceWorkerClient(c: ServiceWorkerClient?) { client = c }
        }
    }
}

/** A cookie jar that answers removeAllCookies when the test says so, as a real one answers later. */
@Implements(CookieManager::class)
class LateJarShadow {
    companion object {
        var answer: ValueCallback<Boolean>? = null
        val jar = object : RoboCookieManager() {
            override fun removeAllCookies(callback: ValueCallback<Boolean>?) {
                super.removeAllCookies(null)
                if (callback != null) answer = callback
            }
        }

        @JvmStatic @Implementation fun getInstance(): CookieManager = jar
    }
}

/** Counts the times the disk cache, one for the whole app, was cleared, whichever web view did it. */
@Implements(WebView::class)
class CacheShadow : ShadowWebView() {
    @Implementation override fun clearCache(includeDiskFiles: Boolean) {
        check(!broken)
        if (includeDiskFiles) cleared++
    }

    companion object {
        var cleared = 0
        var broken = false // as when the phone's WebView is missing or turned off
    }
}

/** Has a key for every alias. */
@Implements(KeyChain::class)
class KeyChainShadow {
    companion object {
        @JvmStatic @Implementation fun getPrivateKey(c: Context, alias: String): PrivateKey = KeyPairGenerator.getInstance("RSA").generateKeyPair().private
        @JvmStatic @Implementation fun getCertificateChain(c: Context, alias: String): Array<X509Certificate> = emptyArray()
    }
}

/** The admin screens (#1111): which addresses may load, what the session cookie says, and when it ends. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], shadows = [WorkerControllerShadow::class, CacheShadow::class])
class AdminActivityTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val server = MockWebServer()
    @Volatile private var refusals = 0 // how many sign-outs the server answers with an error first
    private var answer = MockResponse().setBody("{}").addHeader("Set-Cookie", "clrd_session=s1; Path=/; Max-Age=31536000; HttpOnly; SameSite=Lax")

    @Before fun setUp() {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) = when {
                request.method == "POST" -> answer
                refusals-- > 0 -> MockResponse().setResponseCode(503)
                else -> MockResponse().setResponseCode(204)
            }
        }
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
        app.adminWeb = true
    }

    @After fun tearDown() {
        CacheShadow.broken = false
        server.shutdown()
    }

    private fun ours(base: String, url: String) = isOurs(base.toHttpUrl(), url)

    @Test fun sameOriginOnly() {
        val b = "https://clrd.example"
        for (u in listOf("https://clrd.example", "https://clrd.example/app", "https://clrd.example:443/app?q=1#x", "HTTPS://CLRD.Example/app"))
            assertTrue(u, ours(b, u))
        for (u in listOf(
            "http://clrd.example/app", "https://clrd.example:8443/app", "https://clrd.example.evil.test/", "https://evil.test/clrd.example",
            "https://clrd.example@evil.test/", "https://me@clrd.example/app", "https://me:pw@clrd.example/app", "https://sub.clrd.example/",
            "https://evil.test\\@clrd.example/", "//evil.test/", "intent://clrd.example/#Intent;scheme=https;end", "file:///data/data/x",
            "content://x/y", "javascript:alert(1)", "data:text/html,x", "about:blank", "blob:https://clrd.example/1", "ws://clrd.example/", "",
        )) assertFalse(u, ours(b, u))
        assertTrue(ours("http://10.0.0.5:8080", "http://10.0.0.5:8080/app"))
        assertFalse(ours("http://10.0.0.5:8080", "http://10.0.0.5/app"))
    }

    @Test fun subPathStaysUnderItsOwnPath() {
        for (b in listOf("https://home.example/clrd", "https://home.example/clrd/")) {
            assertTrue(ours(b, "https://home.example/clrd"))
            assertTrue(ours(b, "https://home.example/clrd/app/settings"))
            for (u in listOf("https://home.example/", "https://home.example/clrdx/app", "https://home.example/clrd/../photos", "https://home.example/clrd/%2e%2e/photos"))
                assertFalse(u, ours(b, u))
        }
    }

    private fun sign(base: String = server.url("/").toString()) = webSession(OkHttpClient.Builder().followRedirects(false).build(), base.toHttpUrl(), "tok", "Phone", "install-0123456789")

    @Test fun cookieLineIsRebuiltForThisHostOnly() {
        assertEquals("clrd_session=s1; Path=/; HttpOnly; SameSite=Lax", sign())
        val r = server.takeRequest()
        assertEquals("/api/v1/session", r.path)
        val sent = JSONObject(r.body.readUtf8())
        assertEquals(listOf("tok", "Phone", "install-0123456789"), listOf("token", "name", "install").map(sent::getString))
        answer = MockResponse().setBody("{}").addHeader("Set-Cookie", "other=1").addHeader("Set-Cookie", "clrd_session=s2; Path=/clrd/")
        assertEquals("clrd_session=s2; Path=/clrd/; HttpOnly; SameSite=Lax", sign(server.url("/clrd").toString()))
        assertEquals("/clrd/api/v1/session", server.takeRequest().path)
    }

    @Test fun refusalRedirectAndMissingCookieAreErrors() {
        answer = MockResponse().setResponseCode(401).setBody("""{"error":"invalid token"}""")
        assertEquals("HTTP 401: invalid token", assertThrows(HttpError::class.java) { sign() }.message)
        answer = MockResponse().setResponseCode(307).setHeader("Location", server.url("/elsewhere"))
        assertThrows(HttpError::class.java) { sign() }
        assertEquals(2, server.requestCount) // the token was not sent on to the redirect
        answer = MockResponse().setBody("{}")
        assertThrows(IOException::class.java) { sign() }
    }

    private fun drain() = repeat(3) {
        app.io.submit {}.get(60, TimeUnit.SECONDS)
        shadowOf(Looper.getMainLooper()).idle()
    }
    private fun open(): ActivityController<AdminActivity> = Robolectric.buildActivity(AdminActivity::class.java).setup().also { drain() }
    private fun web(a: AdminActivity): WebView? {
        fun find(v: View): WebView? = v as? WebView ?: (v as? ViewGroup)?.let { g -> (0 until g.childCount).firstNotNullOfOrNull { find(g.getChildAt(it)) } }
        return find(a.window.decorView)
    }
    private fun jar(): String? = CookieManager.getInstance().getCookie(app.serverUrl)
    private fun requests() = generateSequence { server.takeRequest(500, TimeUnit.MILLISECONDS) }.filter { it.path == "/api/v1/session" }.toList()
    private fun req(url: String, main: Boolean = true) = object : WebResourceRequest {
        override fun getUrl() = android.net.Uri.parse(url)
        override fun isForMainFrame() = main
        override fun isRedirect() = false
        override fun hasGesture() = true
        override fun getMethod() = "GET"
        override fun getRequestHeaders() = emptyMap<String, String>()
    }

    private fun assertEnded(a: AdminActivity) {
        drain()
        assertTrue(a.isFinishing)
        assertNull(jar())
        val del = requests().last()
        assertEquals("DELETE", del.method)
        assertEquals("clrd_session=s1", del.getHeader("Cookie"))
    }

    @Test fun opensSettingsSignedInAndClosingSignsOut() {
        val a = open().get()
        val w = web(a)!!
        assertEquals(server.url("/app/settings").toString(), shadowOf(w).lastLoadedUrl)
        assertTrue(jar()!!.contains("clrd_session=s1"))
        assertFalse(w.settings.allowFileAccess)
        assertFalse(w.settings.allowContentAccess)
        a.finish()
        assertEnded(a)
    }

    @Test fun otherLinksGoToTheBrowserOrNowhere() {
        val a = open().get()
        val w = web(a)!!
        val c = w.webViewClient
        assertFalse(c.shouldOverrideUrlLoading(w, req(server.url("/app/stats").toString())))
        assertNull(shadowOf(a).nextStartedActivity)
        assertTrue(c.shouldOverrideUrlLoading(w, req("https://other.example/x")))
        val sent = shadowOf(a).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW to "https://other.example/x", sent.action to sent.dataString)
        assertTrue(c.shouldOverrideUrlLoading(w, req("https://other.example/x", main = false)))
        assertTrue(c.shouldOverrideUrlLoading(w, req("intent://x#Intent;component=me.itsjustin.clrd/.MainActivity;end")))
        assertNull(shadowOf(a).nextStartedActivity)
        assertFalse(a.isFinishing)
        c.onPageStarted(w, "https://other.example/x", null) // a form post gets here without being asked about
        assertEnded(a)
    }

    @Test fun endedSessionCloses() {
        val a = open().get()
        val w = web(a)!!
        w.webViewClient.onReceivedHttpError(w, req(app.serverUrl), WebResourceResponse("text/html", "utf-8", 403, "Forbidden", emptyMap(), null))
        assertFalse(a.isFinishing) // a page this token may not use still explains itself
        w.webViewClient.onReceivedHttpError(w, req(app.serverUrl), WebResourceResponse("text/html", "utf-8", 401, "Unauthorized", emptyMap(), null))
        assertEnded(a)
    }

    /** With the inbox's service worker in place the web view is never told of the 401 above (seen on a phone). */
    @Test fun serviceWorkerNeverInstalls() {
        WorkerControllerShadow.client = null
        open()
        val answer = WorkerControllerShadow.client!!.shouldInterceptRequest(req(server.url("/static/inbox-worker.js").toString()))
        assertEquals(404, answer!!.statusCode)
    }

    @Test fun switchOffEnds() {
        val a = open().get()
        app.adminWeb = false
        assertEnded(a)
    }

    @Test fun switchingServersEnds() {
        val id = app.addAccount("https://b.example", "").id
        app.show(0)
        val a = open().get()
        app.show(id)
        assertEnded(a)
    }

    @Test fun newTokenEnds() {
        val a = open().get()
        app.io.submit { app.account.saveServer(app.serverUrl, "tok2") }.get(60, TimeUnit.SECONDS)
        assertEnded(a)
    }

    @Test fun removingTheServerEnds() {
        val id = app.addAccount(server.url("/").toString(), "tok").id
        app.show(id)
        val a = open().get()
        app.removeAccount(id)
        assertEnded(a)
    }

    @Test fun offMeansItNeverSignsIn() {
        app.adminWeb = false
        val a = open().get()
        assertTrue(a.isFinishing)
        assertEquals(emptyList<RecordedRequest>(), requests())
    }

    @Test fun closedWhileSigningInStillSignsOut() {
        val c = Robolectric.buildActivity(AdminActivity::class.java).setup()
        c.get().finish()
        assertEnded(c.get())
    }

    @Test fun failedSignInSaysWhyAndCloses() {
        answer = MockResponse().setResponseCode(401).setBody("""{"error":"invalid token"}""")
        val a = open().get()
        assertTrue(a.isFinishing)
        assertTrue(org.robolectric.shadows.ShadowToast.getTextOfLatestToast().contains("invalid token"))
    }

    @Test @Config(shadows = [LateJarShadow::class]) fun closedWhileTheJarEmptiesSetsNoCookie() {
        val a = open().get()
        val late = LateJarShadow.answer!!
        a.finish()
        late.onReceiveValue(true)
        assertEnded(a)
    }

    @Test @Config(shadows = [LateJarShadow::class]) fun changedWhileTheJarEmptiesSetsNoCookie() {
        val a = open().get()
        app.account.configGen++
        LateJarShadow.answer!!.onReceiveValue(true)
        assertEnded(a)
    }

    @Test fun refusedSignOutIsTriedAgain() {
        refusals = 2
        val a = open().get()
        a.finish()
        val sent = mutableListOf<RecordedRequest>()
        val end = System.nanoTime() + TimeUnit.SECONDS.toNanos(60)
        while (sent.count { it.method == "DELETE" } < 3 && System.nanoTime() < end) {
            sent += requests()
            shadowOf(Looper.getMainLooper()).idleFor(10, TimeUnit.SECONDS)
        }
        assertEquals(List(3) { "clrd_session=s1" }, sent.filter { it.method == "DELETE" }.map { it.getHeader("Cookie") })
        shadowOf(Looper.getMainLooper()).idleFor(1, TimeUnit.HOURS)
        assertEquals(emptyList<RecordedRequest>(), requests()) // the third one worked
    }

    private fun deletesIn(time: Duration): Int {
        shadowOf(Looper.getMainLooper()).idleFor(time)
        return requests().count { it.method == "DELETE" }
    }

    /** A try offers the server's client certificate, so none may follow once the server is removed. */
    @Test fun removingTheServerStopsTheSignOutTries() {
        refusals = Int.MAX_VALUE
        for (closedBefore in listOf(true, false)) {
            val id = app.addAccount(server.url("/").toString(), "tok").id
            app.show(id)
            drain()
            val a = open().get()
            if (closedBefore) a.finish()
            else app.removeAccount(id)
            drain()
            assertEquals(1, deletesIn(Duration.ZERO)) // the one sent as the screen closed
            if (closedBefore) app.removeAccount(id)
            drain()
            assertEquals("closed before: $closedBefore", 0, deletesIn(Duration.ofHours(1)))
        }
    }

    /** Waiting stands still while the phone sleeps, so the day is measured by the clock and not by the tries. */
    @Test fun signOutTriesStopAfterADayAsleep() {
        refusals = Int.MAX_VALUE
        open().get().finish()
        drain()
        assertEquals(1, deletesIn(Duration.ZERO))
        ShadowSystemClock.advanceBy(Duration.ofSeconds(6)) // the next try is due, and the phone slept before it could run
        Handler(Looper.getMainLooper()).postAtFrontOfQueue { ShadowSystemClock.simulateDeepSleep(Duration.ofHours(25)) }
        assertEquals(0, deletesIn(Duration.ZERO))
    }

    @Test fun aClearThatFailedRunsBeforeTheNextPageLoads() {
        open().get().finish()
        CacheShadow.broken = true
        app.removeAccount(0) // which also drops every setting that is not the phone's own
        drain()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
        assertTrue(open().get().isFinishing) // still owed, so nothing loads
        CacheShadow.broken = false
        CacheShadow.cleared = 0
        val a = open().get()
        assertEquals(1, CacheShadow.cleared)
        assertEquals(server.url("/app/settings").toString(), shadowOf(web(a)!!).lastLoadedUrl)
        a.finish()
        open()
        assertEquals(1, CacheShadow.cleared) // paid once
    }

    private class CertAsk(private val at: okhttp3.HttpUrl) : ClientCertRequest() {
        val said = mutableListOf<String>()
        private fun say(what: String) { said += if (Looper.myLooper() == Looper.getMainLooper()) what else "$what off the main thread" }
        override fun getHost() = at.host
        override fun getPort() = at.port
        override fun getKeyTypes(): Array<String>? = null
        override fun getPrincipals(): Array<Principal>? = null
        override fun proceed(k: PrivateKey?, c: Array<X509Certificate>?) = say("proceed")
        override fun ignore() = say("ignore")
        override fun cancel() = say("cancel")
    }

    @Test @Config(shadows = [KeyChainShadow::class]) fun certificateIsGivenOnTheMainThreadAndNotAfterClosing() {
        app.account.pickClientCert("mine")
        val a = open().get()
        val w = web(a)!!
        val c = w.webViewClient
        val first = CertAsk(server.url("/"))
        c.onReceivedClientCertRequest(w, first)
        drain()
        assertEquals(listOf("proceed"), first.said)
        val late = CertAsk(server.url("/"))
        c.onReceivedClientCertRequest(w, late)
        a.finish()
        drain()
        assertEquals(listOf("ignore"), late.said)
    }

    @Test fun removingTheServerClearsTheDiskCache() {
        val id = app.addAccount(server.url("/").toString(), "tok").id
        app.show(id)
        drain()
        val a = open().get()
        CacheShadow.cleared = 0
        app.removeAccount(id)
        drain()
        assertTrue(CacheShadow.cleared > 0)
        assertTrue(a.isFinishing)
    }

    @Test fun diskCacheIsClearedWithNoScreenOpenAndOnlyWhenOneWas() {
        CacheShadow.cleared = 0
        app.adminWeb = false
        drain()
        assertEquals(0, CacheShadow.cleared) // never opened: no web view is started for nothing
        app.adminWeb = true
        val c = open()
        c.get().finish()
        c.pause().stop().destroy()
        drain()
        CacheShadow.cleared = 0
        app.removeAccount(0)
        drain()
        assertEquals(1, CacheShadow.cleared)
    }
}
