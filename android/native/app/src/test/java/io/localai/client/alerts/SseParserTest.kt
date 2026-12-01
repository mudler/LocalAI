// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import org.junit.Assert.assertEquals
import org.junit.Test

class SseParserTest {
    private val got = mutableListOf<Pair<String, String>>()
    private val p = SseParser { n, d -> got += n to d }

    private fun feed(text: String) = text.split("\n").forEach(p::line)

    @Test
    fun readsNamedEventsAndSkipsComments() {
        feed(": heartbeat\n\nevent: notification\ndata: {\"id\":1}\n\nevent: notifications_changed\ndata: {}\n\n")
        assertEquals(listOf("notification" to "{\"id\":1}", "notifications_changed" to "{}"), got)
    }

    @Test
    fun joinsDataLinesAndHandlesCrlf() {
        feed("data: a\r\ndata: b\r\n\r\n")
        assertEquals(listOf("message" to "a\nb"), got)
    }

    @Test
    fun dropsAnOversizedEvent() {
        val big = "x".repeat(SseParser.MAX_EVENT_CHARS + 1)
        feed("event: notification\ndata: $big\n\nevent: notification\ndata: ok\n\n")
        assertEquals(listOf("notification" to "ok"), got)
    }
}
