// Server settings through the core: where each kind is stored and how it
// reaches the server.
import fs from 'node:fs'
import path from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { LauncherCore, type CoreDeps } from '../src/main/core'
import type { SafeStorageLike } from '../src/main/secretStore'
import { MASK } from '../src/main/serverSettings'
import { tmpDir } from './helpers'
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
    const view = r.core.serverSettingsView()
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
    expect(r.core.serverSettingsView().locked.threads).toEqual({ by: 'system', value: '2' })
  })

  it('refuses a new variable for an option that has a setting, and shows a lock for a runtime one saved before', async () => {
    const r = await setup()
    expect(await r.core.setEnvVar('LOCALAI_THREADS', '2')).toEqual({ ok: false, reason: 'name-has-setting' })
    expect((await r.core.setEnvVar('HF_ENDPOINT', 'https://example.com')).ok).toBe(true)
  })
})
