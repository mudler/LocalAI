// SPDX-License-Identifier: MIT
package io.localai.client.alerts

import org.junit.Assert.assertEquals
import org.junit.Test

class JobTrackerTest {
    private var clock = 0L
    private val t = JobTracker { clock }

    @Test
    fun hundredProgressUpdatesThenAFailureGiveOneResult() {
        val actions = mutableListOf<JobAction>()
        for (i in 1..100) {
            clock += 100
            actions += t.on(JobEvent.Progress("s:1", i))
        }
        actions += t.on(JobEvent.Done("s:1", AlertKind.FAILED))
        // Late progress and a repeated result change nothing.
        actions += t.on(JobEvent.Progress("s:1", 100))
        clock += 10_000
        actions += t.on(JobEvent.Progress("s:1", 50))
        actions += t.on(JobEvent.Done("s:1", AlertKind.FAILED))

        val drawn = actions.filter { it != JobAction.Ignore }
        val results = drawn.filterIsInstance<JobAction.ShowResult>()
        assertEquals(listOf(JobAction.ShowResult("s:1", AlertKind.FAILED)), results)
        assertEquals(drawn.last(), results.single())
        // 10 s of progress at one redraw per second at most, plus the first one.
        val progress = drawn.filterIsInstance<JobAction.ShowProgress>()
        assertEquals(10, progress.size)
    }

    @Test
    fun aRepeatedResultIsIgnored() {
        assertEquals(JobAction.ShowResult("s:2", AlertKind.INSTALLED), t.on(JobEvent.Done("s:2", AlertKind.INSTALLED)))
        assertEquals(JobAction.Ignore, t.on(JobEvent.Done("s:2", AlertKind.INSTALLED)))
        assertEquals(JobAction.Ignore, t.on(JobEvent.Done("s:2", AlertKind.FAILED)))
    }

    @Test
    fun operationsHaveTheirOwnIdentity() {
        t.on(JobEvent.Done("a:1", AlertKind.INSTALLED))
        assertEquals(JobAction.ShowResult("b:1", AlertKind.INSTALLED), t.on(JobEvent.Done("b:1", AlertKind.INSTALLED)))
    }

    @Test
    fun forgetClearsOneScope() {
        t.on(JobEvent.Done("a.x:1", AlertKind.INSTALLED))
        t.on(JobEvent.Done("b.x:1", AlertKind.INSTALLED))
        t.forget("a.")
        assertEquals(JobAction.ShowResult("a.x:1", AlertKind.INSTALLED), t.on(JobEvent.Done("a.x:1", AlertKind.INSTALLED)))
        assertEquals(JobAction.Ignore, t.on(JobEvent.Done("b.x:1", AlertKind.INSTALLED)))
    }

    @Test
    fun progressIsClamped() {
        assertEquals(JobAction.ShowProgress("p:1", 100), t.on(JobEvent.Progress("p:1", 250)))
    }
}
