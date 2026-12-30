import fs from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import generated from '../src/core/serverOptions.generated.json'
import { settingsLaunch } from '../src/core/serverLaunchSettings'
import { fromRuntimeValue, isRuntime, isSecret, SERVER_SETTINGS, SERVER_SETTINGS_EXCLUDED, serverSetting, settingProblem, toRuntimeValue, type ServerOption } from '../src/core/serverSettings'
import { SERVER_SETTINGS_CATALOG } from '../src/core/serverSettingsCatalog'
import type { LauncherConfig } from '../src/main/config'
import type { ConfigStore } from '../src/main/configStore'
import { commandPreview, saveServerSettings, serverSettingsView, type ServerSettingsHost } from '../src/main/serverSettings'
import type { SecretStore } from '../src/main/secretStore'
import type { RuntimePatch } from '../src/main/runtimeSettings'
import { tmpDir } from './helpers'

const options = generated as ServerOption[]
const s = (flag: string) => serverSetting(flag)!

describe('the catalog of server settings', () => {
  it('places every server option: a setting, or an exclusion with a reason', () => {
    const placed = new Set([...SERVER_SETTINGS_CATALOG.map((e) => e.flag), ...Object.keys(SERVER_SETTINGS_EXCLUDED)])
    // Hidden flags are legacy names the server keeps for old installations.
    expect(options.filter((o) => !o.hidden && !placed.has(o.flag)).map((o) => o.flag)).toEqual([])
  })
  it('names only real options, once', () => {
    const flags = SERVER_SETTINGS_CATALOG.map((e) => e.flag)
    expect(new Set(flags).size).toBe(flags.length)
    const real = new Set(options.map((o) => o.flag))
    expect([...flags, ...Object.keys(SERVER_SETTINGS_EXCLUDED)].filter((f) => !real.has(f))).toEqual([])
    expect(flags.filter((f) => f in SERVER_SETTINGS_EXCLUDED)).toEqual([])
  })
  it('masks every credential and agrees with the type of the flag', () => {
    for (const x of SERVER_SETTINGS) {
      if (!x.managed) expect(x.type === 'secret', x.flag).toBe(isSecret(x))
      if (x.option.type === 'bool' && !x.managed) expect(x.type, x.flag).toBe('bool')
      if (x.needs) expect(serverSetting(x.needs), x.flag).toBeDefined()
    }
  })
  it('has no cluster setting', () => {
    expect(SERVER_SETTINGS.filter((x) => x.option.group === 'distributed').map((x) => x.flag)).toEqual([])
  })
})

describe('what reaches the server at start', () => {
  const everything = Object.fromEntries(SERVER_SETTINGS.map((x) => [x.flag, x.option.type === 'bool' ? 'true' : '1']))

  it('passes no runtime setting as a flag or a variable', () => {
    const l = settingsLaunch(everything, everything, {})
    for (const x of SERVER_SETTINGS.filter(isRuntime)) {
      expect(l.flags.has(x.flag), x.flag).toBe(false)
      for (const e of x.option.env ?? []) expect(l.env[e], x.flag).toBeUndefined()
    }
  })
  it('puts credentials in the environment and never in the arguments', () => {
    const l = settingsLaunch({ 'smtp-password': 'plain' }, { 'smtp-password': 'hunter2', 'hf-token': 'hf_x' }, {})
    expect(l.env).toEqual({ LOCALAI_SMTP_PASSWORD: 'hunter2', HF_TOKEN: 'hf_x' })
    expect(l.args).toEqual([])
  })
  it('writes switches with their value and repeats a list flag', () => {
    const l = settingsLaunch({ 'auth-enabled': 'true', 'disable-chats': 'false', 'external-backends': 'a\n\n b,c ' }, {}, {})
    expect(l.args).toContain('--auth-enabled=true')
    expect(l.args).toContain('--disable-chats=false')
    expect(l.args.filter((a) => a.startsWith('--external-backends'))).toEqual(['--external-backends=a', '--external-backends=b\\,c'])
  })
  it('does not override the system environment, and drops a value that does not validate', () => {
    expect(settingsLaunch({ 'auth-enabled': 'true' }, {}, { LOCALAI_AUTH: 'false' }).args).toEqual([])
    expect(settingsLaunch({ 'shutdown-timeout': 'soon' }, {}, {}).args).toEqual([])
  })
})

describe('runtime values', () => {
  it('converts to the field of runtime_settings.json and back, negated where the field is', () => {
    expect(s('disable-shared-pages').option.runtimeKey).toBe('shared_pages_enabled')
    expect(toRuntimeValue(s('disable-shared-pages'), 'true')).toBe(false)
    expect(fromRuntimeValue(s('disable-shared-pages'), false)).toBe('true')
    // The csrf field holds DisableCSRF.
    expect(toRuntimeValue(s('disable-csrf'), 'true')).toBe(true)
    expect(toRuntimeValue(s('threads'), '8')).toBe(8)
    expect(toRuntimeValue(s('pii-default-detectors'), 'a\nb')).toEqual(['a', 'b'])
    expect(toRuntimeValue(s('galleries'), '[{"name":"x","url":"u"}]')).toEqual([{ name: 'x', url: 'u' }])
    expect(fromRuntimeValue(s('threads'), 8)).toBe('8')
    expect(fromRuntimeValue(s('threads'), undefined)).toBeUndefined()
  })
})

describe('validation', () => {
  it.each([
    ['address', '127.0.0.1:8080', undefined],
    ['address', 'localhost', 'hostport'],
    ['shutdown-timeout', '1h30m', undefined],
    ['shutdown-timeout', '30', 'duration'],
    ['upload-limit', '0', 'min'],
    ['vram-budget', '80%', undefined],
    ['vram-budget', 'lots', 'size'],
    ['external-base-url', 'ai.example.com', 'url'],
    ['galleries', '{}', 'json'],
    ['machine-tag', 'a\nb', 'line'],
  ])('%s = %j', (flag, value, want) => {
    expect(settingProblem(s(flag), value)).toBe(want)
  })
})

describe('add-on owner locks', () => {
  function host(over: { owner?: string[]; runtime?: Record<string, unknown>; processEnv?: Record<string, string>; userEnv?: Record<string, string>; pending?: RuntimePatch } = {}) {
    const file = path.join(tmpDir('srv-settings-'), 'runtime_settings.json')
    fs.writeFileSync(file, JSON.stringify(over.runtime ?? {}))
    let config = { extra: {} } as unknown as LauncherConfig
    const applied: RuntimePatch[] = []
    const h: ServerSettingsHost = {
      store: {
        get: () => config,
        update: async (fn: (c: LauncherConfig) => LauncherConfig) => {
          config = fn(config)
        },
      } as unknown as ConfigStore,
      secrets: { state: () => ({ backend: 'session', encryptionAvailable: false, plaintextOptIn: false, unreadable: 0 }), has: () => false, get: () => undefined } as unknown as SecretStore,
      processEnv: over.processEnv ?? {},
      userEnv: () => over.userEnv ?? {},
      runtimeFile: () => file,
      pendingRuntime: () => over.pending ?? {},
      ownerSettings: () => over.owner ?? [],
      applyRuntime: async (p) => {
        applied.push(p)
        return 'applied'
      },
      deferRuntime: () => undefined,
      running: () => false,
      restartRequired: () => false,
      launchChanged: () => undefined,
      buildLaunch: () => ({ args: [], env: {} }),
    }
    return { h, applied }
  }

  it('marks an owner-held runtime setting as an owner lock with no value', () => {
    const { h } = host({ owner: ['auto_upgrade_addons'], runtime: { auto_upgrade_addons: true, threads: 6 } })
    expect(serverSettingsView(h).locked['auto-upgrade-addons']).toEqual({ by: 'owner' })
  })

  it('keeps the system and variable locks ahead of the owner lock', () => {
    const system = host({ owner: ['auto_upgrade_addons'], processEnv: { LOCALAI_AUTO_UPGRADE_ADDONS: 'true' } })
    expect(serverSettingsView(system.h).locked['auto-upgrade-addons']).toEqual({ by: 'system', value: 'true' })
    const variable = host({ owner: ['auto_upgrade_addons'], userEnv: { LOCALAI_AUTO_UPGRADE_ADDONS: 'false' } })
    expect(serverSettingsView(variable.h).locked['auto-upgrade-addons']).toEqual({ by: 'variable' })
  })

  it('leaves owner-held values out of the view and the command preview', () => {
    const { h } = host({ owner: ['auto_upgrade_addons'], runtime: { auto_upgrade_addons: true, threads: 6 } })
    const view = serverSettingsView(h)
    expect(view.values).toEqual({ threads: '6' })
    expect(view.secretsSet).toEqual([])
    const preview = commandPreview(h, {})
    expect(preview.runtime).toEqual({ threads: 6 })
    expect(preview.terminal).not.toContain('auto-upgrade-addons')
  })

  it('also leaves an owner-held credential out of secretsSet', () => {
    const { h } = host({ owner: ['collections_database_url'], runtime: { collections_database_url: 'postgres://u:secret@db/x' } })
    const view = serverSettingsView(h)
    expect(view.locked['collections-database-url']).toEqual({ by: 'owner' })
    expect(view.secretsSet).toEqual([])
  })

  it('refuses a save of an owner-held setting with reason owner and applies nothing', async () => {
    const { h, applied } = host({ owner: ['auto_upgrade_addons'] })
    expect(await saveServerSettings(h, { 'auto-upgrade-addons': 'true' })).toEqual({ ok: false, reason: 'owner', flag: 'auto-upgrade-addons' })
    expect(applied).toEqual([])
  })
})
