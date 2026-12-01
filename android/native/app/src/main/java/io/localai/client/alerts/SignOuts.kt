// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import java.util.concurrent.CopyOnWriteArraySet

/**
 * The WebUI view saw its page send the sign-out request of a server
 * (`POST /api/auth/logout`). The server alerts of that server go at once,
 * without waiting for the inbox stream to notice.
 */
object SignOuts {
    private val listeners = CopyOnWriteArraySet<(String) -> Unit>()

    fun add(cb: (origin: String) -> Unit) {
        listeners.add(cb)
    }

    fun remove(cb: (origin: String) -> Unit) {
        listeners.remove(cb)
    }

    fun signedOut(origin: String) {
        for (cb in listeners) cb(origin)
    }
}
