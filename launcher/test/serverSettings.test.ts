import { describe, expect, it } from 'vitest'
import generated from '../src/core/serverOptions.generated.json'
import { settingsLaunch } from '../src/core/serverLaunchSettings'
import { fromRuntimeValue, isRuntime, isSecret, SERVER_SETTINGS, SERVER_SETTINGS_EXCLUDED, serverSetting, settingProblem, toRuntimeValue, type ServerOption } from '../src/core/serverSettings'
import { SERVER_SETTINGS_CATALOG } from '../src/core/serverSettingsCatalog'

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
