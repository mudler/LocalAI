// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import java.io.IOException
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import okhttp3.Call
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import org.json.JSONException
import org.json.JSONObject

/** The sign-in cookie of one server, read from and written back to its WebUI profile. The cookie never leaves Kotlin. */
interface CookieSource {
    fun cookie(url: String): String?

    /**
     * Keeps a `Set-Cookie` the server sent. The server rotates a session from
     * time to time and deletes the old one, so dropping it would sign the
     * WebUI out.
     */
    fun store(url: String, setCookie: String)
}

/** The newest inbox id seen, per server and account scope. */
interface CheckpointStore {
    fun get(scope: String): Long?
    fun put(scope: String, id: Long)
    fun removePrefix(prefix: String)
}

/** Where alerts go: the notification shade, or a fake in tests. */
interface AlertSink {
    fun apply(serverId: String, action: JobAction, path: String)

    /** One generic "check your inbox" alert for a scope whose checkpoint fell out of the window. */
    fun summary(serverId: String, scope: String)

    /** Removes every alert whose tag starts with `prefix`. */
    fun cancel(prefix: String)
}

/** The saved server to watch. `origin` is where the server answers now (its loopback address for P2P). */
data class WatchTarget(val serverId: String, val origin: String)

/** Why one connection ended. */
enum class WatchEnd {
    /** The stream closed or the network failed: try again after a backoff. */
    RETRY,

    /** Nobody is signed in: wait long, the person may sign in in the WebUI. */
    SIGNED_OUT,

    /** The server has no notification center: stop until the target changes. */
    UNSUPPORTED,

    /** [InboxWatcher.stop] was called. */
    STOPPED,
}

/**
 * Follows the inbox of one server and account while the app process lives.
 * It is not a service and keeps nothing awake: when the system freezes or
 * kills the process the stream ends, and the next start catches up from the
 * checkpoint.
 *
 * Each connection: read the account (`/api/auth/status`), reconcile the inbox
 * (`/api/notifications`) with the checkpoint, then follow
 * `/api/notifications/events`. Nothing it reads or posts marks an item read.
 */
class InboxWatcher(
    private val target: WatchTarget,
    baseClient: OkHttpClient,
    private val cookies: CookieSource,
    private val checkpoints: CheckpointStore,
    private val sink: AlertSink,
    private val tracker: JobTracker,
    private val log: (String) -> Unit = {},
) {
    // The heartbeat comes every 15 s; a minute of silence is a dead stream.
    private val client = baseClient.newBuilder()
        .followRedirects(false)
        .followSslRedirects(false)
        .retryOnConnectionFailure(false)
        .readTimeout(60, TimeUnit.SECONDS)
        .build()

    /** Released by [stop] to end a wait at once. */
    private val wake = Semaphore(0)

    @Volatile private var running = true

    @Volatile private var call: Call? = null

    /** The scope of the account last seen, so a change of account clears the old alerts. */
    @Volatile var scope: String? = null
        private set

    private var thread: Thread? = null

    fun start() {
        val t = Thread({ loop() }, "server-alerts")
        t.isDaemon = true
        thread = t
        t.start()
    }

    fun stop() {
        running = false
        call?.cancel()
        wake.release()
    }

    private fun loop() {
        var attempt = 0
        while (running) {
            val began = System.currentTimeMillis()
            val end = try {
                connect()
            } catch (e: RuntimeException) {
                log("server alerts: unexpected ${e.javaClass.simpleName}")
                WatchEnd.RETRY
            }
            if (!running || end == WatchEnd.STOPPED) return
            if (end == WatchEnd.UNSUPPORTED) {
                log("server alerts: the server has no notification center")
                return
            }
            // A stream that lived a while was healthy: start the backoff again.
            if (System.currentTimeMillis() - began > HEALTHY_MS) attempt = 0
            val wait = if (end == WatchEnd.SIGNED_OUT) SIGNED_OUT_WAIT_MS else backoff(attempt++)
            try {
                wake.tryAcquire(wait, TimeUnit.MILLISECONDS)
            } catch (_: InterruptedException) {
                return
            }
        }
    }

    /** One connection, until it ends. Runs on the caller's thread (tests call it directly). */
    fun connect(): WatchEnd {
        val base = target.origin.toHttpUrlOrNull() ?: return WatchEnd.UNSUPPORTED
        val account = when (val a = account(base)) {
            is Account.Ok -> a.id
            is Account.End -> return a.end
        }
        val s = AlertRules.scope(target.serverId, account)
        val before = scope
        if (before != null && before != s) {
            // Another person signed in: the alerts of the one before go.
            sink.cancel(before + ":")
            tracker.forget(before + ":")
        }
        scope = s
        when (val r = catchUp(base, s)) {
            WatchEnd.RETRY -> {}
            else -> return r
        }
        return follow(base, s)
    }

    private sealed class Account {
        data class Ok(val id: String) : Account()
        data class End(val end: WatchEnd) : Account()
    }

    private fun account(base: okhttp3.HttpUrl): Account {
        val r = get(base.resolve("/api/auth/status")!!) ?: return Account.End(if (running) WatchEnd.RETRY else WatchEnd.STOPPED)
        r.use {
            if (it.code == 404) return Account.End(WatchEnd.UNSUPPORTED)
            if (it.code != 200) return Account.End(WatchEnd.RETRY)
            val o = try {
                JSONObject(it.body?.string().orEmpty())
            } catch (_: JSONException) {
                return Account.End(WatchEnd.RETRY)
            } catch (_: IOException) {
                return Account.End(WatchEnd.RETRY)
            }
            val user = o.optJSONObject("user")
            val id = user?.optString("id", "")?.takeIf { s -> s.isNotEmpty() }
            if (id != null) return Account.Ok(id)
            if (o.optBoolean("authEnabled", false)) {
                signedOut()
                return Account.End(WatchEnd.SIGNED_OUT)
            }
            // Authentication is off: the server keeps one inbox for everyone.
            return Account.Ok(ANONYMOUS)
        }
    }

    /** Signed out: the alerts of this server go, and its checkpoints stay for the next sign-in. */
    private fun signedOut() {
        scope?.let {
            sink.cancel("$it:")
            tracker.forget("$it:")
        }
        scope = null
    }

    private fun catchUp(base: okhttp3.HttpUrl, s: String): WatchEnd {
        val url = base.resolve("/api/notifications?limit=$INBOX_WINDOW")!!
        val r = get(url) ?: return if (running) WatchEnd.RETRY else WatchEnd.STOPPED
        val list = r.use {
            when (it.code) {
                200 -> {}
                404 -> return WatchEnd.UNSUPPORTED
                401, 403 -> {
                    signedOut()
                    return WatchEnd.SIGNED_OUT
                }
                else -> return WatchEnd.RETRY
            }
            try {
                val arr = JSONObject(it.body?.string().orEmpty()).optJSONArray("notifications") ?: return WatchEnd.RETRY
                (0 until arr.length()).mapNotNull { i -> arr.optJSONObject(i)?.let(AlertRules::parseItem) }
            } catch (_: JSONException) {
                return WatchEnd.RETRY
            } catch (_: IOException) {
                return WatchEnd.RETRY
            }
        }
        when (val c = Reconcile.of(list, checkpoints.get(s))) {
            is Catchup.Baseline -> checkpoints.put(s, c.checkpoint)
            is Catchup.Summary -> {
                sink.summary(target.serverId, s)
                checkpoints.put(s, c.checkpoint)
            }
            is Catchup.Items -> {
                for (item in c.items) announce(s, item)
                checkpoints.put(s, c.checkpoint)
            }
        }
        return WatchEnd.RETRY
    }

    private fun follow(base: okhttp3.HttpUrl, s: String): WatchEnd {
        val r = get(base.resolve("/api/notifications/events")!!, stream = true) ?: return if (running) WatchEnd.RETRY else WatchEnd.STOPPED
        r.use {
            when (it.code) {
                200 -> {}
                404 -> return WatchEnd.UNSUPPORTED
                401, 403 -> {
                    signedOut()
                    return WatchEnd.SIGNED_OUT
                }
                else -> return WatchEnd.RETRY
            }
            val parser = SseParser { name, data ->
                if (name != "notification") return@SseParser
                val item = try {
                    AlertRules.parseItem(JSONObject(data))
                } catch (_: JSONException) {
                    null
                } ?: return@SseParser
                // An item at or below the checkpoint was announced or baselined
                // already, maybe by an earlier run of the app: a repeat stays silent.
                // A dismissed alert is therefore never posted again.
                val seen = checkpoints.get(s) ?: 0L
                if (item.id <= seen) return@SseParser
                announce(s, item)
                checkpoints.put(s, item.id)
            }
            try {
                val src = it.body?.source() ?: return WatchEnd.RETRY
                while (running) {
                    val line = src.readUtf8Line() ?: break
                    parser.line(line)
                }
            } catch (_: IOException) {
                // the stream ended
            }
        }
        return if (running) WatchEnd.RETRY else WatchEnd.STOPPED
    }

    private fun announce(s: String, item: InboxItem) {
        // A stopped watcher (sign-out, opt-out) posts nothing more.
        if (!running) return
        val kind = AlertRules.classify(item) ?: return
        val action = tracker.on(JobEvent.Done(AlertRules.tag(s, item.id), kind))
        if (action != JobAction.Ignore) sink.apply(target.serverId, action, AlertRules.safePath(item.link))
    }

    /** A GET with the server's own cookie; null when it failed or was cancelled. */
    private fun get(url: okhttp3.HttpUrl, stream: Boolean = false): Response? {
        if (!running) return null
        val u = url.toString()
        val b = Request.Builder().url(url).header("Accept", if (stream) "text/event-stream" else "application/json")
        cookies.cookie(u)?.takeIf { it.isNotEmpty() }?.let { b.header("Cookie", it) }
        val c = client.newCall(b.build())
        call = c
        return try {
            val r = c.execute()
            for (sc in r.headers("Set-Cookie")) cookies.store(u, sc)
            r
        } catch (_: IOException) {
            null
        }
    }

    companion object {
        const val ANONYMOUS = "anonymous"
        const val HEALTHY_MS = 30_000L
        const val SIGNED_OUT_WAIT_MS = 300_000L
        private const val BACKOFF_START_MS = 1_000L
        private const val BACKOFF_MAX_MS = 60_000L

        /** 1 s, doubled each time, at most 60 s. */
        fun backoff(attempt: Int): Long = minOf(BACKOFF_MAX_MS, BACKOFF_START_MS shl minOf(attempt, 16))
    }
}
