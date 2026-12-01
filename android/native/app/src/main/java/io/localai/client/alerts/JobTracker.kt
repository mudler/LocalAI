// SPDX-License-Identifier: MIT
package io.localai.client.alerts

/** What one operation reported. */
sealed class JobEvent {
    abstract val tag: String

    /** Still running. `percent` is null when the progress is not known. */
    data class Progress(override val tag: String, val percent: Int?) : JobEvent()

    /** The end of the operation. */
    data class Done(override val tag: String, val kind: AlertKind) : JobEvent()
}

/** What the publisher does with one event. */
sealed class JobAction {
    /** Post or replace the quiet, ongoing progress entry of `tag`. */
    data class ShowProgress(val tag: String, val percent: Int?) : JobAction()

    /** Replace the entry of `tag` with its result. */
    data class ShowResult(val tag: String, val kind: AlertKind) : JobAction()

    object Ignore : JobAction()
}

/** Progress of one entry is redrawn at most this often. */
const val PROGRESS_INTERVAL_MS = 1_000L

/** At most this many operations are remembered; the oldest go first. */
const val MAX_TRACKED = 256

/**
 * One notification identity per operation. Progress is throttled; the first
 * result replaces the entry; a repeated result and any progress after it are
 * ignored, so a late progress event never turns a result back into "running".
 * A swipe on the alert does not reach this class: a dismissed result stays
 * finished and is not posted again.
 */
class JobTracker(private val now: () -> Long) {
    private class Entry(var finished: Boolean, var drawnAt: Long, var percent: Int?)

    private val jobs = object : LinkedHashMap<String, Entry>(16, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Entry>?): Boolean = size > MAX_TRACKED
    }

    @Synchronized
    fun on(e: JobEvent): JobAction {
        val j = jobs[e.tag]
        return when (e) {
            is JobEvent.Done -> {
                if (j?.finished == true) return JobAction.Ignore
                jobs[e.tag] = Entry(finished = true, drawnAt = now(), percent = null)
                JobAction.ShowResult(e.tag, e.kind)
            }
            is JobEvent.Progress -> {
                val t = now()
                val pct = e.percent?.coerceIn(0, 100)
                when {
                    j == null -> {
                        jobs[e.tag] = Entry(finished = false, drawnAt = t, percent = pct)
                        JobAction.ShowProgress(e.tag, pct)
                    }
                    j.finished -> JobAction.Ignore
                    pct == j.percent || t - j.drawnAt < PROGRESS_INTERVAL_MS -> JobAction.Ignore
                    else -> {
                        j.drawnAt = t
                        j.percent = pct
                        JobAction.ShowProgress(e.tag, pct)
                    }
                }
            }
        }
    }

    /** Forgets every operation of a scope (sign-out, opt-out, server removal). */
    @Synchronized
    fun forget(prefix: String) {
        jobs.keys.removeAll { it.startsWith(prefix) }
    }
}
