// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.os.Build
import android.os.SystemClock
import android.service.notification.StatusBarNotification
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.filters.MediumTest
import androidx.test.platform.app.InstrumentationRegistry
import io.localai.client.MainActivity
import io.localai.client.R
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Posts real alerts on the emulator and reads them back from the
 * NotificationManager: channel, privacy, one entry per operation, the
 * View details action and the activity it opens.
 */
@RunWith(AndroidJUnit4::class)
@MediumTest
class AlertPublisherTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val app = instrumentation.targetContext
    private val nm = app.getSystemService(NotificationManager::class.java)
    private val publisher = AlertPublisher(app) { TOKEN }

    @Before
    fun allowNotifications() {
        if (Build.VERSION.SDK_INT >= 33) {
            instrumentation.uiAutomation.grantRuntimePermission(app.packageName, Manifest.permission.POST_NOTIFICATIONS)
        }
        nm.cancelAll()
    }

    @After
    fun clear() {
        nm.cancelAll()
    }

    @Test
    fun failedResultIsOnePrivateAlert() {
        publisher.apply(SERVER, JobAction.ShowResult("$SCOPE:1", AlertKind.FAILED), "/app/models")

        val n = eventually { alerts().singleOrNull { it.tag == "$SCOPE:1" } }
        assertEquals(AlertPublisher.NOTIFICATION_ID, n.id)
        val notification = n.notification
        assertEquals(AlertPublisher.CHANNEL_ATTENTION, notification.channelId)
        assertEquals(NotificationManager.IMPORTANCE_DEFAULT, nm.getNotificationChannel(AlertPublisher.CHANNEL_ATTENTION).importance)
        assertEquals(Notification.VISIBILITY_PRIVATE, notification.visibility)
        assertNotNull("no public version for the lock screen", notification.publicVersion)
        assertEquals(app.getString(R.string.alerts_title_failed), notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString())
        assertFalse("a result must be dismissible", n.isOngoing)
        assertEquals(1, notification.actions.size)
        assertEquals(app.getString(R.string.alerts_view_details), notification.actions[0].title.toString())
        if (Build.VERSION.SDK_INT >= 31) {
            assertTrue(notification.contentIntent.isImmutable)
            assertTrue(notification.actions[0].actionIntent.isImmutable)
        }
        // Only local templates: nothing the server sent reaches the shade.
        val shown = listOf(Notification.EXTRA_TITLE, Notification.EXTRA_TEXT, Notification.EXTRA_SUB_TEXT)
            .joinToString(" ") { notification.extras.getCharSequence(it).toString() }
        assertFalse(shown.contains(SERVER))
        assertFalse(shown.contains(TOKEN))
    }

    @Test
    fun resultReplacesProgress() {
        val tag = "$SCOPE:2"
        publisher.apply(SERVER, JobAction.ShowProgress(tag, 40), "/app/models")
        eventually { alerts().singleOrNull { it.tag == tag && it.isOngoing } }

        publisher.apply(SERVER, JobAction.ShowResult(tag, AlertKind.INSTALLED), "/app/models")
        val n = eventually { alerts().singleOrNull { it.tag == tag && !it.isOngoing } }
        assertEquals(1, alerts().count { it.tag == tag })
        assertEquals(AlertPublisher.CHANNEL_JOBS, n.notification.channelId)
        assertEquals(NotificationManager.IMPORTANCE_LOW, nm.getNotificationChannel(AlertPublisher.CHANNEL_JOBS).importance)
        assertEquals(app.getString(R.string.alerts_title_installed), n.notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString())
    }

    @Test
    fun cancelClearsOneServerOnly() {
        publisher.apply(SERVER, JobAction.ShowResult("$SCOPE:3", AlertKind.FAILED), "/app")
        publisher.apply(SERVER, JobAction.ShowResult("$SCOPE:4", AlertKind.INSTALLED), "/app")
        publisher.apply(SERVER, JobAction.ShowResult("$OTHER:1", AlertKind.INSTALLED), "/app")
        eventually { alerts().takeIf { it.size == 3 } }

        publisher.cancel("$SCOPE:")
        val left = eventually { alerts().takeIf { it.size == 1 } }
        assertEquals("$OTHER:1", left.single().tag)
    }

    @Test
    fun viewDetailsOpensTheApp() {
        publisher.apply(SERVER, JobAction.ShowResult("$SCOPE:5", AlertKind.FAILED), "/app/models")
        val n = eventually { alerts().singleOrNull { it.tag == "$SCOPE:5" } }

        val monitor = instrumentation.addMonitor(MainActivity::class.java.name, null, false)
        try {
            n.notification.actions[0].actionIntent.send()
            val activity = instrumentation.waitForMonitorWithTimeout(monitor, TIMEOUT_MS)
            assertNotNull("View details did not open MainActivity", activity)
            val intent = activity.intent
            assertEquals(AlertPublisher.ACTION_OPEN, intent.action)
            assertEquals(SERVER, intent.getStringExtra(AlertPublisher.EXTRA_SERVER))
            assertEquals("/app/models", intent.getStringExtra(AlertPublisher.EXTRA_PATH))
            assertEquals(TOKEN, intent.getStringExtra(AlertPublisher.EXTRA_TOKEN))
            activity.finish()
        } finally {
            instrumentation.removeMonitor(monitor)
        }
    }

    private fun alerts(): List<StatusBarNotification> =
        nm.activeNotifications.filter { it.id == AlertPublisher.NOTIFICATION_ID }

    private fun <T> eventually(check: () -> T?): T {
        val end = SystemClock.uptimeMillis() + TIMEOUT_MS
        while (true) {
            check()?.let { return it }
            if (SystemClock.uptimeMillis() > end) throw AssertionError("alert state not reached; active: ${alerts().map { it.tag }}")
            SystemClock.sleep(100)
        }
    }

    companion object {
        private const val SERVER = "srv-test-1"
        private const val SCOPE = "a1b2c3d4"
        private const val OTHER = "e5f6a7b8"
        private const val TOKEN = "0123456789abcdef"
        private const val TIMEOUT_MS = 10_000L
    }
}
