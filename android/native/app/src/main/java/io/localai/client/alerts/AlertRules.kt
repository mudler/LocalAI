// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import java.security.MessageDigest
import org.json.JSONObject

/**
 * One item of a server's inbox (`GET /api/notifications`, and the
 * `notification` event of `/api/notifications/events`). Only the fields the
 * phone alert needs are read. The title, body and error of the item are never
 * read: they can name a model, a file or a server, and an alert must not
 * carry them (see [AlertKind]).
 */
data class InboxItem(
    val id: Long,
    val code: String,
    val status: String,
    val link: String,
    /** `params.kind`: model, backend, addon or plugin. */
    val subject: String,
    /** `params.action`: install, delete or upgrade. */
    val action: String,
    /** `params.outcome`: failed or cancelled; empty when the operation completed. */
    val outcome: String,
)

/** What a phone alert says. The words are local templates; nothing comes from the server. */
enum class AlertKind { INSTALLED, FAILED }

/** The inbox codes of a model or backend operation (core/services/updatenotify). */
const val CODE_OP_DONE = "updates.opDone"
const val CODE_OP_FAILED = "updates.opFailed"

/** The page an alert opens when its own link is not one the app accepts. */
const val DEFAULT_PATH = "/app/models"

/** The newest items the app reads to catch up: the server's default page size. */
const val INBOX_WINDOW = 50

object AlertRules {
    /** Parses one inbox item. A missing or malformed field gives null: the item is skipped. */
    fun parseItem(o: JSONObject): InboxItem? {
        val id = o.optLong("id", -1)
        if (id <= 0) return null
        val params = o.optJSONObject("params")
        return InboxItem(
            id = id,
            code = o.optString("code", ""),
            status = o.optString("status", ""),
            link = o.optString("link", ""),
            subject = params?.optString("kind", "") ?: "",
            action = params?.optString("action", "") ?: "",
            outcome = params?.optString("outcome", "") ?: "",
        )
    }

    /**
     * The first server alert: the result of a model install. Everything else
     * in the inbox stays in the inbox.
     */
    fun classify(item: InboxItem): AlertKind? {
        if (item.subject != "model" || item.action != "install") return null
        return when (item.code) {
            CODE_OP_DONE -> AlertKind.INSTALLED
            CODE_OP_FAILED -> AlertKind.FAILED
            else -> null
        }
    }

    private val SAFE_PATH = Regex("^/app(/[A-Za-z0-9._~-]+)*/?(\\?[A-Za-z0-9._~=&-]*)?$")

    /**
     * The page an alert opens: the item's link when it is a plain in-app path
     * of the WebUI (`/app/...`, letters, digits and a few marks, no `..`),
     * else [DEFAULT_PATH]. The launcher checks it again against the origin of
     * the saved server before it loads anything.
     */
    fun safePath(link: String): String {
        if (link.length > 300 || !SAFE_PATH.matches(link)) return DEFAULT_PATH
        if (link.split('?')[0].split('/').any { it == ".." || it == "." }) return DEFAULT_PATH
        return link
    }

    /** A short, stable, non-reversible name for `parts`: no server address or account id ever appears as is. */
    fun digest(vararg parts: String): String {
        val md = MessageDigest.getInstance("SHA-256")
        for (p in parts) {
            md.update(p.toByteArray(Charsets.UTF_8))
            md.update(0.toByte())
        }
        return md.digest().take(8).joinToString("") { "%02x".format(it.toInt() and 0xff) }
    }

    /** The scope of a server and account: the prefix of every alert tag and the key of its checkpoint. */
    fun scope(serverId: String, account: String): String = digest("server", serverId) + "." + digest("account", account)

    /** The prefix of every scope of one server, for any account. */
    fun serverPrefix(serverId: String): String = digest("server", serverId) + "."

    /** The tag of one operation's alert: one identity per server, account and operation. */
    fun tag(scope: String, itemId: Long): String = "$scope:$itemId"
}

/** The outcome of reconciling the inbox with the checkpoint. */
sealed class Catchup {
    /** First enable or a reset server: nothing is announced, the checkpoint moves to `checkpoint`. */
    data class Baseline(val checkpoint: Long) : Catchup()

    /** The items newer than the checkpoint, oldest first. */
    data class Items(val items: List<InboxItem>, val checkpoint: Long) : Catchup()

    /** The checkpoint fell out of the window: one generic summary, then the window is the new baseline. */
    data class Summary(val checkpoint: Long) : Catchup()
}

object Reconcile {
    /**
     * `list` is the inbox as the server returns it (newest first, at most
     * `window` items). `saved` is the newest id already seen for this server
     * and account, or null before the first enable.
     */
    fun of(list: List<InboxItem>, saved: Long?, window: Int = INBOX_WINDOW): Catchup {
        val newest = list.maxOfOrNull { it.id } ?: 0L
        if (saved == null) return Catchup.Baseline(newest)
        // The ids went back: another server now answers at this address, or its store was reset.
        if (newest < saved) return Catchup.Baseline(newest)
        val fresh = list.filter { it.id > saved }.sortedBy { it.id }
        val oldest = list.minOfOrNull { it.id } ?: 0L
        // A full window that starts after the checkpoint may hide items in between.
        if (list.size >= window && oldest > saved + 1) return Catchup.Summary(newest)
        return Catchup.Items(fresh, maxOf(saved, newest))
    }
}
