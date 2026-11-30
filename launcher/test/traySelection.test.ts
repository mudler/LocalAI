import { expect, it, vi } from 'vitest'
import { TraySnapshot } from '../src/main/traySnapshot'
import { TraySelection } from '../src/main/trayTarget'

it('cancels prior-account reads on logout, watches only the selected origin, and clears on shutdown', async () => {
  const rows = vi.fn()
  const snapshot = new TraySnapshot(rows)
  let origin = 'https://a.example'
  const watchers = new Map<string, () => void>()
  const fetcher = vi.fn<typeof fetch>(async (_path, init) => new Promise((_resolve, reject) => {
    init?.signal?.addEventListener('abort', () => reject(new Error('cancelled')), { once: true })
  }))
  const selection = new TraySelection(snapshot, () => ({ key: origin, label: origin, state: 'Ready', origin, fetcher }), (origin, changed) => {
    watchers.set(origin, changed)
    return () => { watchers.delete(origin) }
  })
  expect(fetcher).not.toHaveBeenCalled()
  selection.sync()
  selection.sync()
  expect(fetcher).toHaveBeenCalledTimes(2)
  const first = fetcher.mock.calls[0][1]!.signal!
  const logout = watchers.get(origin)!
  logout()
  expect(first.aborted).toBe(true)
  expect(fetcher).toHaveBeenCalledTimes(4)
  origin = 'https://b.example'
  selection.sync()
  expect([...watchers.keys()]).toEqual([origin])
  logout()
  expect(fetcher).toHaveBeenCalledTimes(6)
  selection.stop()
  expect(watchers.size).toBe(0)
  expect(rows).toHaveBeenLastCalledWith([])
})
