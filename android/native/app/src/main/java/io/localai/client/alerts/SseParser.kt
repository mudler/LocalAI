// SPDX-License-Identifier: MIT
package io.localai.client.alerts

/**
 * A minimal server-sent events reader: `event:` and `data:` lines, a blank
 * line ends the event. Comments (the server's heartbeat) and `id:`/`retry:`
 * are ignored. An event larger than [MAX_EVENT_CHARS] is dropped.
 */
class SseParser(private val onEvent: (name: String, data: String) -> Unit) {
    private var name = ""
    private val data = StringBuilder()
    private var tooBig = false

    fun line(raw: String) {
        val l = raw.removeSuffix("\r")
        if (l.isEmpty()) {
            if (data.isNotEmpty() && !tooBig) onEvent(name.ifEmpty { "message" }, data.toString())
            name = ""
            data.setLength(0)
            tooBig = false
            return
        }
        if (l.startsWith(":")) return
        val colon = l.indexOf(':')
        val field = if (colon < 0) l else l.substring(0, colon)
        var value = if (colon < 0) "" else l.substring(colon + 1)
        if (value.startsWith(" ")) value = value.substring(1)
        when (field) {
            "event" -> name = value
            "data" -> {
                if (data.length + value.length > MAX_EVENT_CHARS) {
                    tooBig = true
                    return
                }
                if (data.isNotEmpty()) data.append('\n')
                data.append(value)
            }
        }
    }

    companion object {
        const val MAX_EVENT_CHARS = 64 * 1024
    }
}
