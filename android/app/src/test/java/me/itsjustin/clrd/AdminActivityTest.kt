package me.itsjustin.clrd

import android.content.Intent
import android.os.Looper
import android.view.View
import android.view.ViewGroup
import android.webkit.CookieManager
import android.webkit.ServiceWorkerClient
import android.webkit.ServiceWorkerController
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
import java.io.IOException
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

/** The admin screens (#1111): which addresses may load, what the session cookie says, and when it ends. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], shadows = [WorkerControllerShadow::class])
class AdminActivityTest {
    private val app = ApplicationProvider.getApplicationContext<App>()
    private val server = MockWebServer()
    private var answer = MockResponse().setBody("{}").addHeader("Set-Cookie", "clrd_session=s1; Path=/; Max-Age=31536000; HttpOnly; SameSite=Lax")

    @Before fun setUp() {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) = if (request.method == "POST") answer else MockResponse().setResponseCode(204)
        }
        server.start()
        app.serverUrl = server.url("/").toString()
        app.token = "tok"
        app.adminWeb = true
    }

    @After fun tearDown() = server.shutdown()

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
    private fun requests() = generateSequence { server.takeRequest(100, TimeUnit.MILLISECONDS) }.filter { it.path == "/api/v1/session" }.toList()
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
}
