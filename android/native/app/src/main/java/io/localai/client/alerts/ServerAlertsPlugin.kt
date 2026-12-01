// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.webkit.CookieManager
import androidx.core.app.NotificationManagerCompat
import com.getcapacitor.JSObject
import com.getcapacitor.PermissionState
import com.getcapacitor.Plugin
import com.getcapacitor.PluginCall
import com.getcapacitor.PluginMethod
import com.getcapacitor.annotation.CapacitorPlugin
import com.getcapacitor.annotation.Permission
import com.getcapacitor.annotation.PermissionCallback
import io.localai.client.webui.Profiles
import java.security.SecureRandom
import okhttp3.OkHttpClient

/** Checkpoints in the app's own preferences (excluded from backup and device transfer). */
class PrefsCheckpoints(private val prefs: SharedPreferences) : CheckpointStore {
    override fun get(scope: String): Long? = if (prefs.contains(KEY + scope)) prefs.getLong(KEY + scope, 0) else null

    override fun put(scope: String, id: Long) {
        prefs.edit().putLong(KEY + scope, id).apply()
    }

    override fun removePrefix(prefix: String) {
        val e = prefs.edit()
        for (k in prefs.all.keys) if (k.startsWith(KEY + prefix)) e.remove(k)
        e.apply()
    }

    private companion object {
        const val KEY = "cp."
    }
}

/** The cookie store of one WebUI profile: the same sign-in the WebUI view uses, and the same place a rotated session goes. */
class ProfileCookies(private val cm: CookieManager) : CookieSource {
    override fun cookie(url: String): String? = cm.getCookie(url)

    override fun store(url: String, setCookie: String) {
        cm.setCookie(url, setCookie)
        cm.flush()
    }
}

/**
 * Server alerts (contract: ServerAlertsPlugin in src/plugins/definitions.ts).
 *
 * The launcher names the saved server to follow, its current origin and its
 * WebUI profile; Kotlin reads the inbox with that profile's cookie, so no
 * credential reaches the launcher's JavaScript, and posts typed alerts with
 * local words. A tap gives the launcher the saved server's id and an in-app
 * path, never an address.
 */
@CapacitorPlugin(
    name = "ServerAlerts",
    permissions = [Permission(alias = ServerAlertsPlugin.NOTIFICATIONS, strings = [Manifest.permission.POST_NOTIFICATIONS])],
)
class ServerAlertsPlugin : Plugin() {
    private lateinit var prefs: SharedPreferences
    private lateinit var publisher: AlertPublisher
    private lateinit var checkpoints: PrefsCheckpoints
    private val tracker = JobTracker { System.currentTimeMillis() }
    private val http = OkHttpClient()
    private var watcher: InboxWatcher? = null
    private var watching: WatchTarget? = null
    private var cookieSource: CookieSource? = null
    private var pendingRestart: WatchTarget? = null
    private var pending: JSObject? = null
    private var launchIntent: Intent? = null
    private val main = Handler(Looper.getMainLooper())

    /** A sign-out in the WebUI of the followed server: its alerts go now, and the watcher starts again later to see who is signed in. */
    private val onSignOut: (String) -> Unit = { origin ->
        synchronized(this) {
            val t = watching
            if (t != null && t.origin == origin) {
                val prefix = AlertRules.serverPrefix(t.serverId)
                publisher.cancel(prefix)
                tracker.forget(prefix)
                restart(t)
            }
        }
    }

    override fun load() {
        prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        checkpoints = PrefsCheckpoints(prefs)
        publisher = AlertPublisher(context, ::token)
        SignOuts.add(onSignOut)
        val intent = activity?.intent ?: return
        launchIntent = intent
        // Android re-delivers the original intent from the recents screen: not a new tap.
        if (intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY == 0) pending = openOf(intent)
    }

    /** The token of this install. A tap intent without it did not come from one of this app's alerts. */
    @Synchronized
    private fun token(): String {
        prefs.getString(KEY_TOKEN, null)?.let { return it }
        val b = ByteArray(16)
        SecureRandom().nextBytes(b)
        val t = b.joinToString("") { "%02x".format(it.toInt() and 0xff) }
        prefs.edit().putString(KEY_TOKEN, t).apply()
        return t
    }

    private fun openOf(intent: Intent): JSObject? = try {
        if (intent.action != AlertPublisher.ACTION_OPEN) {
            null
        } else {
            val server = intent.getStringExtra(AlertPublisher.EXTRA_SERVER)
            val path = intent.getStringExtra(AlertPublisher.EXTRA_PATH)
            val tok = intent.getStringExtra(AlertPublisher.EXTRA_TOKEN)
            val known = prefs.getString(KEY_TOKEN, null)
            if (server == null || path == null || known == null || tok != known || !SERVER_ID.matches(server)) {
                null
            } else {
                JSObject().put("serverId", server).put("path", AlertRules.safePath(path))
            }
        }
    } catch (e: RuntimeException) {
        // Extras come from any app; a malformed bundle must not crash the app.
        Log.w(TAG, "ignored an alert intent with unreadable extras")
        null
    }

    override fun handleOnNewIntent(intent: Intent) {
        super.handleOnNewIntent(intent)
        if (intent === launchIntent) return
        val o = openOf(intent) ?: return
        // Kept until the launcher listens: a tap during start-up is not lost.
        notifyListeners("open", o, true)
    }

    /** The tap the app was started with, once. */
    @PluginMethod
    fun takeOpen(call: PluginCall) {
        val o = pending
        pending = null
        call.resolve(o ?: JSObject())
    }

    /** Asks for POST_NOTIFICATIONS (Android 13+) when the person turns alerts on. */
    @PluginMethod
    fun requestPermission(call: PluginCall) {
        if (Build.VERSION.SDK_INT < 33 || getPermissionState(NOTIFICATIONS) == PermissionState.GRANTED) {
            call.resolve(JSObject().put("granted", NotificationManagerCompat.from(context).areNotificationsEnabled()))
            return
        }
        requestPermissionForAlias(NOTIFICATIONS, call, "permissionAnswered")
    }

    @PermissionCallback
    private fun permissionAnswered(call: PluginCall) {
        call.resolve(JSObject().put("granted", getPermissionState(NOTIFICATIONS) == PermissionState.GRANTED))
    }

    /**
     * Follows the inbox of `serverId` at `origin` with the cookie of
     * `profile`. Replaces any server followed before. The same target again
     * does nothing.
     */
    @PluginMethod
    fun watch(call: PluginCall) {
        val serverId = call.getString("serverId")
        val origin = call.getString("origin")
        val profile = call.getString("profile")
        if (serverId == null || origin == null || profile == null || !SERVER_ID.matches(serverId)) {
            call.reject("serverId, origin and profile are required", "invalid")
            return
        }
        try {
            Profiles.validate(profile)
        } catch (e: IllegalArgumentException) {
            call.reject("bad profile", "invalid")
            return
        }
        val target = WatchTarget(serverId, origin)
        // The profile store must be used on the UI thread.
        activity.runOnUiThread {
            synchronized(this) {
                if (watching == target) {
                    call.resolve()
                    return@runOnUiThread
                }
                stopWatcher()
                val cm = try {
                    Profiles.cookieManager(profile)
                } catch (e: RuntimeException) {
                    call.reject("the WebUI profile is unavailable", "unavailable")
                    return@runOnUiThread
                }
                startWatcher(target, ProfileCookies(cm))
            }
            call.resolve()
        }
    }

    /** Stops following. The alerts already posted stay. */
    @PluginMethod
    fun unwatch(call: PluginCall) {
        synchronized(this) { stopWatcher() }
        call.resolve()
    }

    /** The server was removed: stop following it, clear its alerts and its checkpoints. */
    @PluginMethod
    fun forgetServer(call: PluginCall) {
        val serverId = call.getString("serverId") ?: return call.reject("serverId is required", "invalid")
        synchronized(this) {
            if (watching?.serverId == serverId) stopWatcher()
        }
        val prefix = AlertRules.serverPrefix(serverId)
        publisher.cancel(prefix)
        tracker.forget(prefix)
        checkpoints.removePrefix(prefix)
        call.resolve()
    }

    /** Alerts turned off: stop, clear every alert and every checkpoint, so turning them on again baselines anew. */
    @PluginMethod
    fun disable(call: PluginCall) {
        synchronized(this) { stopWatcher() }
        publisher.cancel("")
        tracker.forget("")
        checkpoints.removePrefix("")
        call.resolve()
    }

    /** Stops the watcher and starts a new one for the same target after the sign-out has reached the server. */
    private fun restart(t: WatchTarget) {
        val cookies = cookieSource ?: return
        stopWatcher()
        pendingRestart = t
        main.postDelayed({
            synchronized(this) {
                // unwatch, disable or another watch came in between.
                if (pendingRestart != t || watcher != null) return@postDelayed
                startWatcher(t, cookies)
            }
        }, RESTART_AFTER_SIGN_OUT_MS)
    }

    private fun startWatcher(t: WatchTarget, cookies: CookieSource) {
        val w = InboxWatcher(t, http, cookies, checkpoints, publisher, tracker) { Log.i(TAG, it) }
        watcher = w
        watching = t
        cookieSource = cookies
        w.start()
    }

    private fun stopWatcher() {
        pendingRestart = null
        watcher?.stop()
        watcher = null
        watching = null
    }

    override fun handleOnDestroy() {
        SignOuts.remove(onSignOut)
        main.removeCallbacksAndMessages(null)
        synchronized(this) { stopWatcher() }
        super.handleOnDestroy()
    }

    companion object {
        const val NOTIFICATIONS = "notifications"
        private const val PREFS = "server_alerts"
        private const val KEY_TOKEN = "token"
        private const val TAG = "ServerAlerts"
        private const val RESTART_AFTER_SIGN_OUT_MS = 3_000L
        private val SERVER_ID = Regex("[A-Za-z0-9._-]{1,128}")
    }
}
