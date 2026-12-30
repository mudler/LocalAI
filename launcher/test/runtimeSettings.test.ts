import { describe, expect, it, vi } from 'vitest'
import { fetchOwnerSettings } from '../src/main/runtimeSettings'

const jsonResponse = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })

describe('reading the add-on owner settings from the server', () => {
  it('returns the list of owner keys and sends the Bearer header', async () => {
    const fetchFn = vi.fn(async () => jsonResponse({ addon_owner_settings: ['auto_upgrade_addons', 2, 'chats_egress_ceiling'], api_keys: ['lai-secret-key'] }))
    const keys = await fetchOwnerSettings('http://127.0.0.1:8080', 'lai-secret-key', fetchFn as unknown as typeof fetch)
    expect(keys).toEqual(['auto_upgrade_addons', 'chats_egress_ceiling'])
    expect(fetchFn).toHaveBeenCalledTimes(1)
    const [url, init] = fetchFn.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('http://127.0.0.1:8080/api/settings')
    expect(init.method).toBeUndefined()
    expect(init.headers).toEqual({ Authorization: 'Bearer lai-secret-key' })
    expect(init.signal).toBeInstanceOf(AbortSignal)
  })

  it('falls back to auto_upgrade_addons for an older server with no list', async () => {
    const fetchFn = vi.fn(async () => jsonResponse({ addon_host_settings_authority: 'owner_required', api_keys: ['lai-secret-key'] }))
    await expect(fetchOwnerSettings('http://127.0.0.1:8080', 'k', fetchFn as unknown as typeof fetch)).resolves.toEqual(['auto_upgrade_addons'])
  })

  it('returns no keys when add-ons are off', async () => {
    const fetchFn = vi.fn(async () => jsonResponse({ auto_upgrade_addons: false, threads: 4, api_keys: ['lai-secret-key'] }))
    await expect(fetchOwnerSettings('http://127.0.0.1:8080', undefined, fetchFn as unknown as typeof fetch)).resolves.toEqual([])
    const [, init] = fetchFn.mock.calls[0] as unknown as [string, RequestInit]
    expect(init.headers).toEqual({})
  })

  it('throws with the status only on a non-2xx answer', async () => {
    const fetchFn = vi.fn(async () => new Response('{"api_keys":["lai-secret-key"]}', { status: 409 }))
    const err = await fetchOwnerSettings('http://127.0.0.1:8080', 'lai-secret-key', fetchFn as unknown as typeof fetch).catch((e: Error) => e)
    expect(err).toBeInstanceOf(Error)
    expect((err as Error).message).toContain('409')
    expect((err as Error).message).not.toContain('lai-secret-key')
  })

  it('throws on a body that is not a JSON object, without echoing it', async () => {
    for (const body of ['not json lai-secret-key', JSON.stringify(['lai-secret-key']), JSON.stringify(null), JSON.stringify('lai-secret-key')]) {
      const fetchFn = vi.fn(async () => new Response(body, { status: 200 }))
      const err = await fetchOwnerSettings('http://127.0.0.1:8080', 'lai-secret-key', fetchFn as unknown as typeof fetch).catch((e: Error) => e)
      expect(err).toBeInstanceOf(Error)
      expect((err as Error).message).not.toContain('lai-secret-key')
    }
  })
})
