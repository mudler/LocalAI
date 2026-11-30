import { describe, expect, it, vi } from 'vitest'
import { TraySnapshot } from '../src/main/traySnapshot'

const modelData = { loaded_models: [{ id: 'llama' }, { id: 'whisper' }, { id: 'gemma' }] }
const devices = { devices: [{ online: true }, { online: false }, { online: true }] }
const tick = () => new Promise(resolve => setImmediate(resolve))
const json = (body: unknown) => Response.json(body)
function harness() {
  let rows: string[] = []
  const now = vi.fn(() => new Date(2026, 10, 26, 14, 32))
  const snapshot = new TraySnapshot(r => { rows = r }, now)
  return { snapshot, rows: () => rows, now }
}

describe('tray snapshot', () => {
  it('seeds on readiness, not repeated state notifications, and coalesces pending refreshes', async () => {
    const h = harness()
    const get = vi.fn(async (path: unknown) => json(path === '/system' ? modelData : devices))
    h.snapshot.select('office', 'Office server', 'Starting')
    expect(h.rows()).toEqual(['Office server · Starting', 'Not checked yet'])
    h.snapshot.select('office', 'Office server', 'Ready', get)
    h.snapshot.select('office', 'Office server', 'Ready', get)
    await h.snapshot.refresh()
    await tick()
    expect(get.mock.calls.map(([path]) => path)).toEqual(['/system', '/api/p2p/me/devices'])
    expect(h.rows()).toEqual(['Office server · Ready', 'Loaded models (3): llama, whisper, +1 more', 'P2P online: 2', 'Last checked: 14:32 (2026-11-26)'])
    h.snapshot.resume()
    expect(h.rows().at(-1)).toMatch(/stale/)
    expect(get).toHaveBeenCalledTimes(2)
    await h.snapshot.refresh()
    expect(get).toHaveBeenCalledTimes(4)
    expect(h.rows().at(-1)).not.toMatch(/stale/)
  })

  it('keeps a successful model list on optional metric failure without dating the complete check anew', async () => {
    const h = harness()
    let fail = false
    const get = async (path: unknown) => path === '/system' ? json(modelData) : fail ? new Response(null, { status: 404 }) : json(devices)
    h.snapshot.select('local', 'Local', 'Ready', get)
    await tick()
    fail = true
    h.now.mockReturnValue(new Date(2026, 10, 27, 9, 1))
    await h.snapshot.refresh()
    expect(h.rows().join('\n')).toContain('Loaded models (3): llama, whisper, +1 more')
    expect(h.rows()).toContain('P2P online: unavailable')
    expect(h.rows().at(-1)).toBe('Last checked: 14:32 (2026-11-26) · stale')
  })

  it('marks a partial model sample stale after resume', async () => {
    const h = harness()
    h.snapshot.select('a', 'A', 'Ready', async path => path === '/system' ? json(modelData) : new Response(null, { status: 404 }))
    await tick()
    h.snapshot.resume()
    expect(h.rows().at(-1)).toMatch(/stale/)
  })

  it.each([[401, 'Sign in required'], [403, 'Admin access required'], [503, 'Server unavailable']] as const)('never treats HTTP %i as an empty list', async (status, message) => {
    const h = harness()
    h.snapshot.select('one', 'One', 'Ready', async () => new Response(null, { status }))
    await tick()
    expect(h.rows()).toContain(message)
    expect(h.rows()).not.toContain('No models loaded')
  })

  it('accepts empty arrays but rejects malformed or oversized data', async () => {
    const h = harness()
    let system = json({ loaded_models: [] })
    h.snapshot.select('one', 'One', 'Ready', async path => path === '/system' ? system : json({ devices: [] }))
    await tick()
    expect(h.rows()).toContain('No models loaded')
    expect(h.rows()).toContain('P2P online: 0')
    for (const body of [{}, { loaded_models: [{}] }, { loaded_models: [], padding: 'x'.repeat(524288) }]) {
      system = json(body)
      await h.snapshot.refresh()
      expect(h.rows()).toContain('Server unavailable')
    }
  })

  it.each(['switch', 'logout', 'restart'])('ignores stale replies after %s even upon returning to the same origin', async transition => {
    const h = harness()
    let release!: () => void
    const delayed = new Promise<void>(resolve => { release = resolve })
    const old: typeof fetch = async path => { await delayed; return json(path === '/system' ? modelData : devices) }
    h.snapshot.select('a', 'A', 'Ready', old)
    if (transition === 'switch') h.snapshot.select('b', 'B', 'Starting')
    if (transition === 'logout') h.snapshot.invalidate()
    if (transition === 'restart') h.snapshot.select('a', 'A', 'Stopped')
    h.snapshot.select('a', 'A', 'Ready', async path => json(path === '/system' ? { loaded_models: [] } : { devices: [] }))
    await tick()
    release()
    await tick()
    expect(h.rows()).toContain('No models loaded')
    expect(h.rows()).toContain('P2P online: 0')
    expect(h.rows().join(' ')).not.toContain('llama')
  })
})
