// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AlertRulesTest {
    private fun op(id: Long, code: String, kind: String = "model", action: String = "install", link: String = "/app/models") =
        InboxItem(id, code, "ok", link, kind, action, "")

    @Test
    fun parsesTheFieldsItNeedsAndNothingElse() {
        val o = JSONObject(
            """{"id":7,"kind":"needs_attention","status":"failed","title":"Model secret-name: the install failed",
               "body":"SECRET-ERROR","link":"/app/models","code":"updates.opFailed",
               "params":{"kind":"model","action":"install","name":"secret-name","outcome":"failed","error":"SECRET-ERROR"}}""",
        )
        val item = AlertRules.parseItem(o)!!
        assertEquals(InboxItem(7, CODE_OP_FAILED, "failed", "/app/models", "model", "install", "failed"), item)
        // The item keeps no title, body, name or error: an alert cannot show them.
        assertTrue(!item.toString().contains("SECRET"))
        assertTrue(!item.toString().contains("secret-name"))
    }

    @Test
    fun anItemWithoutAnIdIsSkipped() {
        assertNull(AlertRules.parseItem(JSONObject("""{"code":"updates.opDone"}""")))
        assertNull(AlertRules.parseItem(JSONObject("""{"id":0}""")))
    }

    @Test
    fun onlyModelInstallResultsBecomeAlerts() {
        assertEquals(AlertKind.INSTALLED, AlertRules.classify(op(1, CODE_OP_DONE)))
        assertEquals(AlertKind.FAILED, AlertRules.classify(op(1, CODE_OP_FAILED)))
        assertNull(AlertRules.classify(op(1, CODE_OP_DONE, kind = "backend")))
        assertNull(AlertRules.classify(op(1, CODE_OP_DONE, action = "delete")))
        assertNull(AlertRules.classify(op(1, "updates.digest")))
    }

    @Test
    fun safePathKeepsPlainInAppPathsOnly() {
        assertEquals("/app/models", AlertRules.safePath("/app/models"))
        assertEquals("/app/addons?tab=plugins", AlertRules.safePath("/app/addons?tab=plugins"))
        for (bad in listOf("", "https://evil.example/app", "//evil.example/app", "/app/../api/x", "/app/%2e%2e/x", "/api/notifications", "/app\\x", "javascript:alert(1)")) {
            assertEquals(bad, DEFAULT_PATH, AlertRules.safePath(bad))
        }
    }

    @Test
    fun scopesSeparateServersAndAccountsWithoutNamingThem() {
        val a = AlertRules.scope("srv1", "alice")
        assertNotEquals(a, AlertRules.scope("srv1", "bob"))
        assertNotEquals(a, AlertRules.scope("srv2", "alice"))
        assertTrue(a.startsWith(AlertRules.serverPrefix("srv1")))
        assertTrue(!a.contains("srv1") && !a.contains("alice"))
        // Two accounts with colliding item ids get two identities.
        assertNotEquals(AlertRules.tag(a, 5), AlertRules.tag(AlertRules.scope("srv1", "bob"), 5))
    }

    @Test
    fun firstEnableBaselinesAndAnnouncesNothing() {
        val list = listOf(op(9, CODE_OP_FAILED), op(8, CODE_OP_DONE))
        assertEquals(Catchup.Baseline(9), Reconcile.of(list, null))
        assertEquals(Catchup.Baseline(0), Reconcile.of(emptyList(), null))
    }

    @Test
    fun catchUpGivesTheNewItemsOldestFirst() {
        val list = listOf(op(12, CODE_OP_FAILED), op(11, CODE_OP_DONE), op(10, CODE_OP_DONE))
        val c = Reconcile.of(list, 10) as Catchup.Items
        assertEquals(listOf(11L, 12L), c.items.map { it.id })
        assertEquals(12L, c.checkpoint)
    }

    @Test
    fun aCheckpointOutsideTheWindowGivesOneSummary() {
        val list = (200L downTo 151L).map { op(it, CODE_OP_DONE) }
        assertEquals(Catchup.Summary(200), Reconcile.of(list, 100, window = 50))
        // The window reaches the checkpoint: the items, no summary.
        val near = (200L downTo 151L).map { op(it, CODE_OP_DONE) }
        assertTrue(Reconcile.of(near, 150, window = 50) is Catchup.Items)
    }

    @Test
    fun idsThatWentBackBaselineAgain() {
        assertEquals(Catchup.Baseline(3), Reconcile.of(listOf(op(3, CODE_OP_DONE)), 40))
    }
}
