// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import io.localai.client.MainActivity
import io.localai.client.R

/**
 * Posts server alerts in the notification shade, with the same parts as the
 * P2P service notification (NotificationChannel, NotificationCompat.Builder,
 * NotificationManager) but no service.
 *
 * Privacy: every word is a local template. The lock screen and paired
 * devices see a generic public version (VISIBILITY_PRIVATE). The tap and the
 * View details action open the app with the saved server's id, the in-app
 * path and the install token; the launcher resolves the server's current
 * address itself.
 */
class AlertPublisher(context: Context, private val token: () -> String) : AlertSink {
    private val app = context.applicationContext
    private val nm = app.getSystemService(NotificationManager::class.java)

    override fun apply(serverId: String, action: JobAction, path: String) {
        when (action) {
            is JobAction.ShowResult -> post(serverId, action.tag, path, result(action.kind))
            is JobAction.ShowProgress -> post(serverId, action.tag, path, progress(action.percent))
            JobAction.Ignore -> {}
        }
    }

    override fun summary(serverId: String, scope: String) {
        val b = base(CHANNEL_JOBS, R.string.alerts_title_summary, R.string.alerts_public_done).setAutoCancel(true)
        post(serverId, AlertRules.tag(scope, SUMMARY_ID), "/app", b)
    }

    override fun cancel(prefix: String) {
        try {
            for (n in nm.activeNotifications) {
                if (n.tag?.startsWith(prefix) == true) nm.cancel(n.tag, n.id)
            }
        } catch (e: RuntimeException) {
            Log.w(TAG, "could not clear server alerts", e)
        }
    }

    private fun result(kind: AlertKind): NotificationCompat.Builder = when (kind) {
        AlertKind.INSTALLED -> base(CHANNEL_JOBS, R.string.alerts_title_installed, R.string.alerts_public_done)
        AlertKind.FAILED -> base(CHANNEL_ATTENTION, R.string.alerts_title_failed, R.string.alerts_public_attention)
            .setCategory(NotificationCompat.CATEGORY_ERROR)
    }.setAutoCancel(true).setOngoing(false)

    private fun progress(percent: Int?): NotificationCompat.Builder =
        base(CHANNEL_JOBS, R.string.alerts_title_running, R.string.alerts_public_done)
            .setOngoing(true)
            .setSilent(true)
            .setProgress(100, percent ?: 0, percent == null)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)

    private fun base(channel: String, title: Int, public: Int): NotificationCompat.Builder {
        ensureChannels()
        val publicVersion = NotificationCompat.Builder(app, channel)
            .setSmallIcon(R.drawable.ic_stat_alert)
            .setContentTitle(app.getString(public))
            .build()
        return NotificationCompat.Builder(app, channel)
            .setSmallIcon(R.drawable.ic_stat_alert)
            .setContentTitle(app.getString(title))
            .setContentText(app.getString(R.string.alerts_text))
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(publicVersion)
            .setOnlyAlertOnce(true)
            .setPriority(NotificationCompat.PRIORITY_DEFAULT)
    }

    private fun post(serverId: String, tag: String, path: String, b: NotificationCompat.Builder) {
        // Denied permission, a blocked channel and Do Not Disturb are the
        // person's choices: the inbox still has the item, nothing is forced.
        if (!NotificationManagerCompat.from(app).areNotificationsEnabled()) return
        val open = openIntent(serverId, path, tag)
        b.setContentIntent(open)
            .addAction(0, app.getString(R.string.alerts_view_details), open)
            .setGroup(tag.substringBefore('.'))
        try {
            nm.notify(tag, NOTIFICATION_ID, b.build())
        } catch (e: SecurityException) {
            Log.w(TAG, "notifications are not allowed")
        }
    }

    private fun openIntent(serverId: String, path: String, tag: String): PendingIntent =
        // One request code per alert, so two alerts never share their extras.
        PendingIntent.getActivity(app, tag.hashCode(), detailsIntent(serverId, path), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

    /** The activity intent behind the tap and View details. Internal so the emulator test can match the posted PendingIntent. */
    internal fun detailsIntent(serverId: String, path: String): Intent =
        Intent(app, MainActivity::class.java)
            .setAction(ACTION_OPEN)
            .putExtra(EXTRA_SERVER, serverId)
            .putExtra(EXTRA_PATH, path)
            .putExtra(EXTRA_TOKEN, token())
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)

    /** Creates the channels once. A channel the person changed or blocked is never recreated. */
    private fun ensureChannels() {
        if (nm.getNotificationChannel(CHANNEL_JOBS) == null) {
            val ch = NotificationChannel(CHANNEL_JOBS, app.getString(R.string.alerts_channel_jobs), NotificationManager.IMPORTANCE_LOW)
            ch.description = app.getString(R.string.alerts_channel_jobs_description)
            ch.lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
            nm.createNotificationChannel(ch)
        }
        if (nm.getNotificationChannel(CHANNEL_ATTENTION) == null) {
            val ch = NotificationChannel(CHANNEL_ATTENTION, app.getString(R.string.alerts_channel_attention), NotificationManager.IMPORTANCE_DEFAULT)
            ch.description = app.getString(R.string.alerts_channel_attention_description)
            ch.lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
            nm.createNotificationChannel(ch)
        }
    }

    companion object {
        const val CHANNEL_JOBS = "jobs"
        const val CHANNEL_ATTENTION = "attention"
        const val NOTIFICATION_ID = 42
        const val ACTION_OPEN = "io.localai.client.alerts.OPEN"
        const val EXTRA_SERVER = "io.localai.client.alerts.SERVER"
        const val EXTRA_PATH = "io.localai.client.alerts.PATH"
        const val EXTRA_TOKEN = "io.localai.client.alerts.TOKEN"
        private const val SUMMARY_ID = 0L
        private const val TAG = "ServerAlerts"
    }
}
