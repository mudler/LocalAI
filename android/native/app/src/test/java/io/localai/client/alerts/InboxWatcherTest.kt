// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class InboxWatcherTest {
    private lateinit var server: MockWebServer
    private val sink = FakeSink()
    private val checkpoints = MemCheckpoints()
    private val cookies = FakeCookies()
    private val logs = mutableListOf<String>()
    private val tracker = JobTracker { 0L }

    private var status = """{"authEnabled":true,"user":{"id":"u1"}}"""
    private var list = "[]"
    private var listCode = 200
    private var events = ""

    @Before
    fun setUp() {
        server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when (request.path!!.substringBefore('?')) {
                "/api/auth/status" -> MockResponse().setBody(status).addHeader("Set-Cookie", "session=rotated; Path=/; HttpOnly")
                "/api/notifications" -> MockResponse().setResponseCode(listCode).setBody("""{"notifications":$list,"unread":0,"total":0}""")
                "/api/notifications/events" -> MockResponse().addHeader("Content-Type", "text/event-stream").setBody(events)
                else -> MockResponse().setResponseCode(404)
            }
        }
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    private fun watcher() = InboxWatcher(
        WatchTarget("srv1", server.url("/").toString().removeSuffix("/")),
        OkHttpClient(),
        cookies,
        checkpoints,
        sink,
        tracker,
    ) { logs += it }

    private fun item(id: Long, code: String, outcome: String = "") =
        """{"id":$id,"kind":"needs_attention","status":"failed","title":"Model SECRET-NAME failed","body":"SECRET-ERROR",
           "link":"/app/models","code":"$code","params":{"kind":"model","action":"install","name":"SECRET-NAME","outcome":"$outcome"}}"""

    private fun event(json: String) = "event: notification\ndata: ${json.replace("\n", "")}\n\n"

    @Test
    fun firstEnableBaselinesThenOneFailedJobGivesOneAlert() {
        list = "[${item(5, CODE_OP_FAILED, "failed")},${item(4, CODE_OP_DONE)}]"
        val failed = item(6, CODE_OP_FAILED, "failed")
        events = ": hb\n\n" + event(failed) + event(failed) + event(item(3, CODE_OP_DONE)) +
            "event: notifications_changed\ndata: {}\n\n"

        assertEquals(WatchEnd.RETRY, watcher().connect())

        val scope = AlertRules.scope("srv1", "u1")
        assertEquals(listOf(Posted("srv1", JobAction.ShowResult(AlertRules.tag(scope, 6), AlertKind.FAILED), "/app/models")), sink.posted)
        assertEquals(6L, checkpoints.get(scope))
    }

    @Test
    fun theWebuiCookieIsSentAndARotatedSessionIsKept() {
        cookies.value = "session=abc"
        watcher().connect()
        assertEquals("session=abc", server.takeRequest().getHeader("Cookie"))
        assertTrue(cookies.stored.any { it.startsWith("session=rotated") })
    }

    @Test
    fun catchUpAnnouncesWhatCameWhileAway() {
        val scope = AlertRules.scope("srv1", "u1")
        checkpoints.put(scope, 4)
        list = "[${item(6, CODE_OP_DONE)},${item(5, CODE_OP_FAILED, "failed")},${item(4, CODE_OP_DONE)}]"
        watcher().connect()
        assertEquals(listOf(5L, 6L), sink.posted.map { (it.action as JobAction.ShowResult).tag.substringAfter(':').toLong() })
    }

    @Test
    fun aServerWithoutTheInboxIsUnsupported() {
        listCode = 404
        assertEquals(WatchEnd.UNSUPPORTED, watcher().connect())
        assertTrue(sink.posted.isEmpty())
    }

    @Test
    fun signOutClearsTheAlertsOfTheAccount() {
        val w = watcher()
        w.connect()
        val scope = w.scope!!
        status = """{"authEnabled":true,"user":null}"""
        assertEquals(WatchEnd.SIGNED_OUT, w.connect())
        assertEquals(listOf("$scope:"), sink.cancelled)
    }

    @Test
    fun anotherAccountClearsTheAlertsOfTheOneBefore() {
        val w = watcher()
        w.connect()
        val first = w.scope!!
        status = """{"authEnabled":true,"user":{"id":"u2"}}"""
        w.connect()
        assertEquals(listOf("$first:"), sink.cancelled)
    }

    @Test
    fun authOffUsesTheSharedInbox() {
        status = """{"authEnabled":false,"user":null}"""
        val w = watcher()
        w.connect()
        assertEquals(AlertRules.scope("srv1", InboxWatcher.ANONYMOUS), w.scope)
    }

    @Test
    fun nothingPrivateReachesTheLogsOrTheAlerts() {
        list = "[]"
        checkpoints.put(AlertRules.scope("srv1", "u1"), 0)
        events = event(item(1, CODE_OP_FAILED, "failed"))
        watcher().connect()
        val all = logs.joinToString() + sink.posted.joinToString()
        assertTrue(!all.contains("SECRET"))
        assertTrue(!all.contains(server.hostName + ":" + server.port))
    }

    @Test
    fun backoffDoublesUpToAMinute() {
        assertEquals(1_000L, InboxWatcher.backoff(0))
        assertEquals(8_000L, InboxWatcher.backoff(3))
        assertEquals(60_000L, InboxWatcher.backoff(30))
    }

    data class Posted(val serverId: String, val action: JobAction, val path: String)

    class FakeSink : AlertSink {
        val posted = mutableListOf<Posted>()
        val cancelled = mutableListOf<String>()
        val summaries = mutableListOf<String>()
        override fun apply(serverId: String, action: JobAction, path: String) {
            posted += Posted(serverId, action, path)
        }
        override fun summary(serverId: String, scope: String) {
            summaries += scope
        }
        override fun cancel(prefix: String) {
            cancelled += prefix
        }
    }

    class MemCheckpoints : CheckpointStore {
        private val m = mutableMapOf<String, Long>()
        override fun get(scope: String): Long? = m[scope]
        override fun put(scope: String, id: Long) {
            m[scope] = id
        }
        override fun removePrefix(prefix: String) {
            m.keys.removeAll { it.startsWith(prefix) }
        }
    }

    class FakeCookies : CookieSource {
        var value: String? = null
        val stored = mutableListOf<String>()
        override fun cookie(url: String): String? = value
        override fun store(url: String, setCookie: String) {
            stored += setCookie
        }
    }
}
