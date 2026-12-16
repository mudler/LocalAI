// The quit sequence of the launcher. No Electron import.
//
// Every step runs on its own: a step that throws or does not finish within its
// time limit is logged and skipped, and the exit always happens. A second
// request while a quit runs is ignored, so a stuck step must never decide
// whether the process ends.

export interface ShutdownStep {
  name: string
  run: () => void | Promise<void>
  /** Time limit of the step. Default: 5000 ms. */
  timeoutMs?: number
}

export interface ShutdownOptions {
  steps: ShutdownStep[]
  /** Ends the process. Runs once, after the last step. */
  exit: (code: number) => void
  log?: (line: string) => void
  /** Limit for the whole sequence; when it passes, `exit` runs even if a step is still running. Default: 30000 ms. */
  totalTimeoutMs?: number
}

const timedOut = Symbol('timed out')

async function withLimit(p: Promise<void>, ms: number): Promise<void | typeof timedOut> {
  let timer: NodeJS.Timeout | undefined
  const limit = new Promise<typeof timedOut>((resolve) => {
    timer = setTimeout(() => resolve(timedOut), ms)
  })
  try {
    return await Promise.race([p, limit])
  } finally {
    if (timer) clearTimeout(timer)
  }
}

/** Runs the steps in order, then exits with `code`. Never rejects and never skips the exit. */
export async function runShutdown(o: ShutdownOptions, code = 0): Promise<void> {
  const log = o.log ?? (() => undefined)
  let exited = false
  const exitOnce = () => {
    if (exited) return
    exited = true
    log('shutdown: exit')
    o.exit(code)
  }
  const watchdog = setTimeout(() => {
    log(`shutdown: the whole sequence took more than ${o.totalTimeoutMs ?? 30_000} ms, exiting`)
    exitOnce()
  }, o.totalTimeoutMs ?? 30_000)
  try {
    for (const s of o.steps) {
      if (exited) return
      log(`shutdown: ${s.name}`)
      const result = await withLimit(
        Promise.resolve().then(s.run),
        s.timeoutMs ?? 5000,
      ).catch((e: unknown) => {
        log(`shutdown: ${s.name} failed: ${e instanceof Error ? e.message : String(e)}`)
      })
      if (result === timedOut) log(`shutdown: ${s.name} did not finish in ${s.timeoutMs ?? 5000} ms, going on`)
    }
  } finally {
    clearTimeout(watchdog)
    exitOnce()
  }
}
