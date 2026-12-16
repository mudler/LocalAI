import { describe, expect, it, vi } from 'vitest'
import { runShutdown } from '../src/main/shutdown'

describe('runShutdown', () => {
  it('runs the steps in order, then exits once', async () => {
    const order: string[] = []
    await runShutdown({
      exit: (c) => order.push(`exit ${c}`),
      steps: [
        { name: 'a', run: () => void order.push('a') },
        { name: 'b', run: async () => void order.push('b') },
      ],
    })
    expect(order).toEqual(['a', 'b', 'exit 0'])
  })

  it('exits when a step throws, and still runs the later steps', async () => {
    const order: string[] = []
    const log: string[] = []
    await runShutdown(
      {
        log: (l) => log.push(l),
        exit: () => order.push('exit'),
        steps: [
          { name: 'tray', run: () => { throw new Error('menu') } },
          { name: 'core', run: () => void order.push('core') },
        ],
      },
      3,
    )
    expect(order).toEqual(['core', 'exit'])
    expect(log).toContain('shutdown: tray failed: menu')
  })

  it('exits when a step never finishes', async () => {
    vi.useFakeTimers()
    try {
      const exit = vi.fn()
      const done = runShutdown({
        exit,
        steps: [{ name: 'stuck', run: () => new Promise<void>(() => undefined), timeoutMs: 1000 }],
      })
      await vi.advanceTimersByTimeAsync(1001)
      await done
      expect(exit).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('exits at the total limit even when steps keep running', async () => {
    vi.useFakeTimers()
    try {
      const exit = vi.fn()
      const done = runShutdown({
        exit,
        totalTimeoutMs: 1500,
        steps: [
          { name: 's1', run: () => new Promise<void>(() => undefined), timeoutMs: 1000 },
          { name: 's2', run: () => new Promise<void>(() => undefined), timeoutMs: 1000 },
        ],
      })
      await vi.advanceTimersByTimeAsync(1600)
      expect(exit).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(2000)
      await done
      expect(exit).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })
})
