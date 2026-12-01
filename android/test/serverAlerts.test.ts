// SPDX-License-Identifier: MIT
import { afterEach, describe, expect, it } from 'vitest'
import { CONFIG_FILE } from '../src/core/configIO'
import { ClientCore, profileFor } from '../src/core/clientCore'
import { alertUrl, SERVER_ALERTS_KEY, ServerAlerts } from '../src/core/serverAlerts'
import { fakeAlerts, fakePlatform, flush, type FakeAlerts, type FakePlatform } from './fakes/plugins'

const AI = 'https://ai.example.com'
const OFFICE = 'https://office.example.com'

const saved = (extra: Record<string, unknown> = {}) =>
  JSON.stringify({
    remotes: [
      { id: 'srv_00000001', name: 'GPU box', url: AI },
      { id: 'srv_00000002', name: 'Office', url: OFFICE },
    ],
    default_target: 'srv_00000001',
    ...extra,
  })

const names = (a: FakeAlerts) => a.calls.map((c) => c.name)

describe('alertUrl', () => {
  const servers = [{ id: 'srv_00000001', url: AI }]

  it('opens the path on the saved server, never on another origin', () => {
    expect(alertUrl({ serverId: 'srv_00000001', path: '/app/models' }, servers)).toEqual({ serverId: 'srv_00000001', url: `${AI}/app/models` })
    expect(alertUrl({ serverId: 'srv_00000001', path: '//evil.example/app' }, servers)).toBeUndefined()
    expect(alertUrl({ serverId: 'srv_00000001', path: 'https://evil.example/app' }, servers)).toBeUndefined()
    expect(alertUrl({ serverId: 'srv_00000001', path: '/app/../api' }, servers)).toBeUndefined()
  })

  it('opens nothing for a removed server or an empty tap', () => {
    expect(alertUrl({ serverId: 'srv_gone', path: '/app/models' }, servers)).toBeUndefined()
    expect(alertUrl({}, servers)).toBeUndefined()
  })
})

describe('ServerAlerts', () => {
  const make = () => {
    const plugin = fakeAlerts()
    return { plugin, a: new ServerAlerts({ plugin, profileOf: async (o) => `p:${o}`, log: () => undefined }) }
  }

  it('watches the target only while enabled, and once', async () => {
    const { plugin, a } = make()
    await a.sync(false, { serverId: 's1', origin: AI }, ['s1'])
    expect(names(plugin)).toEqual([])
    await a.sync(true, { serverId: 's1', origin: AI }, ['s1'])
    await a.sync(true, { serverId: 's1', origin: AI }, ['s1'])
    expect(plugin.calls).toEqual([{ name: 'watch', args: [{ serverId: 's1', origin: AI, profile: `p:${AI}` }] }])
    await a.sync(true, undefined, ['s1'])
    expect(names(plugin)).toEqual(['watch', 'unwatch'])
  })

  it('forgets a removed server', async () => {
    const { plugin, a } = make()
    await a.sync(true, { serverId: 's1', origin: AI }, ['s1', 's2'])
    await a.sync(true, { serverId: 's1', origin: AI }, ['s1'])
    await flush()
    expect(plugin.calls).toContainEqual({ name: 'forgetServer', args: [{ serverId: 's2' }] })
  })
})

describe('ClientCore server alerts', () => {
  let open: ClientCore[] = []
  afterEach(async () => {
    for (const c of open) await c.shutdown()
    open = []
  })

  async function start(p: FakePlatform & { alerts: FakeAlerts }): Promise<ClientCore> {
    const core = await ClientCore.open(p)
    open.push(core)
    await flush()
    return core
  }

  const platform = (files: Record<string, string>) => ({ ...fakePlatform({ files, answers: { [AI]: 'ok', [OFFICE]: 'ok' } }), alerts: fakeAlerts() })

  it('is off by default: nothing is watched and the switch reads off', async () => {
    const p = platform({ [CONFIG_FILE]: saved() })
    const core = await start(p)
    expect(core.windowSettings().desktopNotifications).toBe(false)
    expect(names(p.alerts)).not.toContain('watch')
  })

  it('turning it on asks for the permission, saves the setting and watches the default server', async () => {
    const p = platform({ [CONFIG_FILE]: saved() })
    const core = await start(p)
    const v = await core.setServerAlerts(true)
    await flush()
    expect(v.desktopNotifications).toBe(true)
    expect(names(p.alerts)).toContain('requestPermission')
    expect(p.alerts.calls).toContainEqual({ name: 'watch', args: [{ serverId: 'srv_00000001', origin: AI, profile: await profileFor(AI) }] })
    expect(JSON.parse(p.files.files.get(CONFIG_FILE)!)[SERVER_ALERTS_KEY]).toBe(true)
  })

  it('a refused permission leaves it off', async () => {
    const p = platform({ [CONFIG_FILE]: saved() })
    p.alerts.granted = false
    const core = await start(p)
    expect((await core.setServerAlerts(true)).desktopNotifications).toBe(false)
    expect(names(p.alerts)).not.toContain('watch')
  })

  it('turning it off clears the alerts and checkpoints', async () => {
    const p = platform({ [CONFIG_FILE]: saved({ [SERVER_ALERTS_KEY]: true }) })
    const core = await start(p)
    await core.setServerAlerts(false)
    await flush()
    expect(names(p.alerts)).toContain('disable')
  })

  it('removing a server forgets it', async () => {
    const p = platform({ [CONFIG_FILE]: saved({ [SERVER_ALERTS_KEY]: true }) })
    const core = await start(p)
    await core.servers.removeServer('srv_00000002')
    await flush()
    expect(p.alerts.calls).toContainEqual({ name: 'forgetServer', args: [{ serverId: 'srv_00000002' }] })
  })

  it('a tap at cold start opens the saved server and then the alert page', async () => {
    const p = platform({ [CONFIG_FILE]: saved({ [SERVER_ALERTS_KEY]: true }) })
    p.alerts.initial = { serverId: 'srv_00000002', path: '/app/models' }
    const core = await start(p)
    await flush()
    expect(core.servers.serversView().defaultId).toBe('srv_00000002')
    // The page loads, then the deep link navigates in the same view.
    p.webui.emit('loaded')
    await flush()
    const urls = p.webui.calls.filter((c) => c.name === 'show' || c.name === 'navigate').map((c) => (c.args[0] as { url: string }).url)
    expect(urls.some((u) => u.startsWith(OFFICE))).toBe(true)
  })

  it('a tap for a removed server opens nothing', async () => {
    const p = platform({ [CONFIG_FILE]: saved({ [SERVER_ALERTS_KEY]: true }) })
    const core = await start(p)
    expect(await core.openAlert({ serverId: 'srv_gone', path: '/app/models' })).toBe(false)
  })
})
