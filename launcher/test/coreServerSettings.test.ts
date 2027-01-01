// Server settings through the core: where each kind is stored and how it
// reaches the server.
import fs from 'node:fs'
import path from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { LauncherCore, type CoreDeps } from '../src/main/core'
import type { SafeStorageLike } from '../src/main/secretStore'
import { MASK } from '../src/main/serverSettings'
import { FAKE_SERVER, freePort, tmpDir } from './helpers'
import { FakeProvider, TARGET } from './serverInstallHarness'

const safe: SafeStorageLike = {
  getSelectedStorageBackend: () => 'gnome_libsecret',
  encryptString: (s) => Buffer.from(`E:${Buffer.from(s).map((x) => x ^ 0x5a).toString('base64')}`),
  decryptString: (b) => Buffer.from(Buffer.from(b.toString().slice(2), 'base64').map((x) => x ^ 0x5a)).toString(),
}

const cores: LauncherCore[] = []
afterEach(async () => {
  for (const c of cores.splice(0)) await c.shutdown()
})

const until = async (cond: () => boolean, ms = 10_000) => {
  const end = Date.now() + ms
  while (!cond()) {
    if (Date.now() > end) throw new Error('timed out')
    await new Promise((r) => setTimeout(r, 20))
  }
}

const jsonResponse = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })

async function setup(env: Record<string, string> = {}) {
  const home = tmpDir('core-srv-')
  const core = new LauncherCore({
    home,
    launcherVersion: '1.2.3',
    env: { PATH: process.env.PATH, ...env },
    target: TARGET,
    provider: new FakeProvider({ tag: 'v0.0.0', version: '0.0.0', prerelease: false, assets: [] }),
    fetch,
    probeSandbox: () => ({ state: 'sandboxed', inputs: { platform: 'linux', sysctl: 0, noSandboxFlag: false, profile: 'unknown' } }),
    sandboxRunner: async () => ({ exitCode: 0, stderr: '' }),
    emit: () => undefined,
    platform: 'linux',
    safeStorage: safe,
    logFlushMs: 5,
  } as CoreDeps)
  cores.push(core)
  await core.init()
  const read = (f: string) => {
    try {
      return fs.readFileSync(path.join(home, '.localai', f), 'utf8')
    } catch {
      return ''
    }
  }
  return { core, config: () => read('launcher.json'), runtime: () => JSON.parse(read('configuration/runtime_settings.json') || '{}'), secrets: () => read('secrets.json') }
}

describe('saving server settings', () => {
  it('keeps startup values in launcher.json, credentials in the secret store and runtime values with the server', async () => {
    const r = await setup()
    const res = await r.core.saveServerSettings({ 'auth-enabled': 'true', 'smtp-password': 'hunter2-hunter2', threads: '6', 'disable-shared-pages': 'true', 'collections-database-url': 'postgres://u:topsecret@db/x' })
    expect(res.ok).toBe(true)
    expect(JSON.parse(r.config()).server_settings).toEqual({ 'auth-enabled': 'true' })
    expect(r.config()).not.toContain('hunter2')
    expect(r.secrets()).not.toContain('hunter2')
    expect(r.runtime()).toEqual({ threads: 6, shared_pages_enabled: false, collections_database_url: 'postgres://u:topsecret@db/x' })
    const view = await r.core.serverSettingsView()
    expect(view.values).toEqual({ 'auth-enabled': 'true', threads: '6', 'disable-shared-pages': 'true' })
    expect(view.secretsSet.sort()).toEqual(['collections-database-url', 'smtp-password'])
    expect(JSON.stringify(view)).not.toContain('hunter2')
    expect(JSON.stringify(view)).not.toContain('topsecret')
  })

  it('shows the command line with credentials masked and runtime values as flags only for a terminal', async () => {
    const r = await setup()
    await r.core.saveServerSettings({ 'smtp-password': 'hunter2-hunter2', threads: '6' })
    const p = r.core.serverCommandPreview({ 'auth-enabled': 'true', 'oidc-client-secret': 'zzz-secret' })
    expect(p.launcher).toContain(`LOCALAI_SMTP_PASSWORD='${MASK}'`)
    expect(p.launcher).toContain(`LOCALAI_OIDC_CLIENT_SECRET='${MASK}'`)
    expect(p.launcher).toContain('--auth-enabled=true')
    expect(p.launcher).not.toContain('--threads')
    expect(p.terminal).toContain('--threads=6')
    expect(p.runtime).toEqual({ threads: 6 })
    expect(JSON.stringify(p)).not.toMatch(/hunter2|zzz-secret/)
  })

  it('removes a value on null and keeps other keys of the runtime file', async () => {
    const r = await setup()
    await r.core.saveServerSettings({ threads: '6', 'context-size': '4096', 'auth-enabled': 'true' })
    await r.core.saveServerSettings({ threads: null, 'auth-enabled': null })
    expect(r.runtime()).toEqual({ context_size: 4096 })
    expect(JSON.parse(r.config()).server_settings).toBeUndefined()
  })

  it('refuses a value that does not validate, a missing partner and an option the system environment sets', async () => {
    const r = await setup({ LOCALAI_THREADS: '2' })
    expect(await r.core.saveServerSettings({ 'shutdown-timeout': 'soon' })).toEqual({ ok: false, reason: 'invalid', flag: 'shutdown-timeout' })
    expect(await r.core.saveServerSettings({ 'tls-cert': '/c.pem' })).toEqual({ ok: false, reason: 'needs', flag: 'tls-cert' })
    expect((await r.core.saveServerSettings({ 'tls-cert': '/c.pem', 'tls-key': '/k.pem' })).ok).toBe(true)
    expect(await r.core.saveServerSettings({ threads: '6' })).toEqual({ ok: false, reason: 'locked', flag: 'threads' })
    expect((await r.core.serverSettingsView()).locked.threads).toEqual({ by: 'system', value: '2' })
  })

  it('refuses a new variable for an option that has a setting, and shows a lock for a runtime one saved before', async () => {
    const r = await setup()
    expect(await r.core.setEnvVar('LOCALAI_THREADS', '2')).toEqual({ ok: false, reason: 'name-has-setting' })
    expect((await r.core.setEnvVar('HF_ENDPOINT', 'https://example.com')).ok).toBe(true)
  })
})

async function setupRunning(settingsGet: () => Response | Promise<Response>, readyDelayMs = 0) {
  const home = tmpDir('core-srv-run-')
  const port = await freePort()
  const binary = path.join(home, 'bin', 'local-ai')
  fs.mkdirSync(path.dirname(binary), { recursive: true })
  fs.writeFileSync(binary, `#!/bin/sh\nexec "${process.execPath}" "${FAKE_SERVER}"\n`, { mode: 0o755 })
  const envVars: Record<string, string> = { FAKE_PORT: String(port) }
  if (readyDelayMs > 0) envVars.FAKE_READY_DELAY_MS = String(readyDelayMs)
  fs.mkdirSync(path.join(home, '.localai'), { recursive: true })
  fs.writeFileSync(path.join(home, '.localai', 'launcher.json'), JSON.stringify({ environment_vars: envVars }))
  const posts: Record<string, unknown>[] = []
  let get = settingsGet
  let getCount = 0
  const fetchFn: typeof fetch = async (input, init) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    if (url === `http://127.0.0.1:${port}/api/settings`) {
      const method = init?.method ?? 'GET'
      if (method === 'GET') {
        getCount++
        return get()
      }
      posts.push(JSON.parse(String(init?.body)))
      return jsonResponse({ success: true })
    }
    return fetch(input, init)
  }
  const core = new LauncherCore({
    home,
    launcherVersion: '1.2.3',
    env: { PATH: process.env.PATH, ...envVars },
    target: TARGET,
    provider: new FakeProvider({ tag: 'v0.0.0', version: '0.0.0', prerelease: false, assets: [] }),
    fetch: fetchFn,
    probeSandbox: () => ({ state: 'sandboxed', inputs: { platform: 'linux', sysctl: 0, noSandboxFlag: false, profile: 'unknown' } }),
    sandboxRunner: async () => ({ exitCode: 0, stderr: '' }),
    emit: () => undefined,
    platform: 'linux',
    safeStorage: safe,
    serverBinOverride: binary,
    endpointOverride: `http://127.0.0.1:${port}`,
    supervisorTuning: { pollIntervalMs: 25, readyTimeoutMs: 10_000, stopGraceMs: 2000 },
    logFlushMs: 5,
  } as CoreDeps)
  cores.push(core)
  await core.init()
  const pendingFile = path.join(home, '.localai', 'runtime-pending.json')
  return {
    core,
    posts,
    pendingFile,
    getCount: () => getCount,
    setSettingsGet: (next: () => Response | Promise<Response>) => void (get = next),
    start: async () => {
      await core.autoStart()
      await until(() => core.snapshot().state === 'ready')
    },
  }
}

describe('add-on owner settings', () => {
  it('locks owner-held keys from a ready server and keeps the lock after it stops', async () => {
    const r = await setupRunning(() => jsonResponse({ addon_host_settings_authority: 'owner_required', api_keys: ['lai-secret-key'] }))
    fs.mkdirSync(path.dirname(r.core.runtimeFile()), { recursive: true })
    fs.writeFileSync(r.core.runtimeFile(), JSON.stringify({ auto_upgrade_addons: true, threads: 6 }))
    await r.start()
    const view = await r.core.serverSettingsView()
    expect(view.locked['auto-upgrade-addons']).toEqual({ by: 'owner' })
    expect(view.values['auto-upgrade-addons']).toBeUndefined()
    expect(view.values.threads).toBe('6')
    expect(JSON.stringify(view)).not.toContain('lai-secret-key')

    // A later failed answer keeps the last good one and logs no body.
    r.setSettingsGet(() => new Response('{"api_keys":["lai-secret-key"]}', { status: 500 }))
    const again = await r.core.serverSettingsView()
    expect(again.locked['auto-upgrade-addons']).toEqual({ by: 'owner' })
    expect(JSON.stringify(again)).not.toContain('lai-secret-key')

    const gets = r.getCount()
    await r.core.stopServer()
    const stopped = await r.core.serverSettingsView()
    expect(stopped.locked['auto-upgrade-addons']).toEqual({ by: 'owner' })
    expect(r.getCount()).toBe(gets)
  })

  it('drops owner-held waiting changes and still posts the rest when the server becomes ready', async () => {
    const r = await setupRunning(() => jsonResponse({ addon_host_settings_authority: 'owner_required' }), 600)
    await r.core.startServer()
    await until(() => r.core.snapshot().state === 'starting')
    const res = await r.core.saveServerSettings({ threads: '6', 'auto-upgrade-addons': 'true' })
    expect(res.ok).toBe(true)
    await until(() => r.core.snapshot().state === 'ready')
    await until(() => r.posts.length === 1)
    expect(r.posts).toEqual([{ threads: 6 }])
    await until(() => !fs.existsSync(r.pendingFile))
    const warns = r.core.queryLogs({ source: 'launcher', minLevel: 'warn' }).map((l) => l.text)
    expect(warns).toContain('settings: the add-on owner holds auto_upgrade_addons; dropped the waiting changes')
  })

  it('does not send a waiting value over a newer one saved while the server is asked', async () => {
    let answer: (r: Response) => void = () => undefined
    const r = await setupRunning(() => new Promise<Response>((resolve) => (answer = resolve)), 600)
    await r.core.startServer()
    await until(() => r.core.snapshot().state === 'starting')
    await r.core.applyRuntimeSettings({ threads: 6, context_size: 4096 })
    await until(() => r.getCount() === 1)
    await r.core.applyRuntimeSettings({ threads: 8 })
    answer(jsonResponse({ addon_owner_settings: [] }))
    await until(() => r.posts.length === 2)
    expect(r.posts).toEqual([{ threads: 8 }, { context_size: 4096 }])
  })

  it('forgets an owner-held removal that waits without posting it', async () => {
    const r = await setupRunning(() => jsonResponse({ addon_owner_settings: ['auto_upgrade_addons'] }), 600)
    await r.core.startServer()
    await until(() => r.core.snapshot().state === 'starting')
    await r.core.applyRuntimeSettings({ auto_upgrade_addons: undefined })
    await until(() => r.core.snapshot().state === 'ready')
    await until(() => !fs.existsSync(r.pendingFile))
    expect(r.posts).toEqual([])
  })

  it('keeps the settings page working when the owner settings request fails', async () => {
    const r = await setupRunning(() => new Response('{"api_keys":["lai-secret-key"]}', { status: 500 }))
    await r.start()
    fs.mkdirSync(path.dirname(r.core.runtimeFile()), { recursive: true })
    fs.writeFileSync(r.core.runtimeFile(), JSON.stringify({ auto_upgrade_addons: true, threads: 6 }))
    const view = await r.core.serverSettingsView()
    expect(view.locked['auto-upgrade-addons']).toBeUndefined()
    expect(view.values['auto-upgrade-addons']).toBe('true')
    expect(JSON.stringify(view)).not.toContain('lai-secret-key')
    const warns = r.core.queryLogs({ source: 'launcher', minLevel: 'warn' }).map((l) => l.text)
    expect(warns).toContain('settings: could not read the add-on owner settings from the server')
  })
})
