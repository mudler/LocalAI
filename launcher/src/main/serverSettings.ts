// The Settings handlers for server options (core/serverSettings.ts): what the
// screen shows, how a change is saved, and the equivalent command line. No
// Electron import. Secrets go to the secret store and never back to the
// renderer.
import { settingsLaunch, systemValue } from '../core/serverLaunchSettings'
import {
  SERVER_SETTINGS,
  envName,
  fromRuntimeValue,
  isEditable,
  isRuntime,
  isSecret,
  listItems,
  runtimeDefault,
  serverSetting,
  settingProblem,
  toRuntimeValue,
  type ServerSetting,
} from '../core/serverSettings'
import type { CommandPreview, SaveServerSettingsResult, ServerSettingsChanges, ServerSettingsView } from '../shared/types'
import { serverSettingValues, withServerSettingValues, type ConfigStore } from './configStore'
import { readRuntimeSettings, type RuntimePatch } from './runtimeSettings'
import { runtimeSettingsDisabled } from './serverLaunch'
import { settingSecret, type SecretStore } from './secretStore'

export const MASK = '••••••••'

export interface ServerSettingsHost {
  store: ConfigStore
  secrets: SecretStore
  processEnv: NodeJS.ProcessEnv
  userEnv(): Record<string, string>
  runtimeFile(): string
  /** Runtime changes that wait for the next start. */
  pendingRuntime(): RuntimePatch
  applyRuntime(patch: RuntimePatch): Promise<'applied' | 'saved' | 'next-start'>
  /** Queues a change for the next start without sending it now. */
  deferRuntime(patch: RuntimePatch): void
  /** Runtime keys the running server says the add-on owner holds. */
  ownerSettings(): readonly string[]
  running(): boolean
  restartRequired(): boolean
  /** The startup settings changed. */
  launchChanged(): void
  /** The arguments and variable names of the launch built from these saved values. */
  buildLaunch(values: Record<string, string>, secrets: Record<string, string>): { args: string[]; env: Record<string, string> }
}

/** The saved startup credentials by flag. */
export function savedSettingSecrets(secrets: SecretStore): Record<string, string> {
  const out: Record<string, string> = {}
  for (const s of SERVER_SETTINGS) {
    if (!isEditable(s) || isRuntime(s) || !isSecret(s)) continue
    const v = secrets.get(settingSecret(s.flag))
    if (v !== undefined) out[s.flag] = v
  }
  return out
}

function locks(h: ServerSettingsHost): ServerSettingsView['locked'] {
  const out: ServerSettingsView['locked'] = {}
  const userEnv = h.userEnv()
  const owner = new Set(h.ownerSettings())
  for (const s of SERVER_SETTINGS) {
    if (!isEditable(s)) continue
    const system = systemValue(s, h.processEnv)
    if (system !== undefined) {
      out[s.flag] = { by: 'system', ...(isSecret(s) ? {} : { value: system }) }
      continue
    }
    // A variable wins over runtime_settings.json; a flag wins over a variable.
    if (isRuntime(s) && systemValue(s, userEnv) !== undefined) {
      out[s.flag] = { by: 'variable' }
      continue
    }
    // The add-on owner is the authority for these runtime keys while add-ons are on.
    if (isRuntime(s) && owner.has(s.option.runtimeKey!)) out[s.flag] = { by: 'owner' }
  }
  return out
}

export function serverSettingsView(h: ServerSettingsHost): ServerSettingsView {
  const saved = serverSettingValues(h.store.get())
  const values: Record<string, string> = {}
  const secretsSet: string[] = []
  let file: Record<string, unknown> = {}
  let runtimeUnreadable = false
  try {
    file = readRuntimeSettings(h.runtimeFile())
  } catch {
    runtimeUnreadable = true
  }
  const pending = h.pendingRuntime()
  for (const k of Object.keys(pending)) file[k] = pending[k]
  const locked = locks(h)
  for (const s of SERVER_SETTINGS) {
    if (!isEditable(s)) continue
    if (isRuntime(s)) {
      // An owner-held key is policy from the owner, not the local file's copy.
      if (locked[s.flag]?.by === 'owner') continue
      const v = fromRuntimeValue(s, file[s.option.runtimeKey!])
      if (v === undefined) continue
      if (isSecret(s)) secretsSet.push(s.flag)
      else values[s.flag] = v
    } else if (isSecret(s)) {
      if (h.secrets.has(settingSecret(s.flag))) secretsSet.push(s.flag)
    } else if (saved[s.flag] !== undefined) {
      values[s.flag] = saved[s.flag]
    }
  }
  return {
    values,
    secretsSet,
    locked,
    running: h.running(),
    restartRequired: h.restartRequired(),
    runtimeUnreadable,
    runtimeDisabled: runtimeSettingsDisabled(h.processEnv, h.userEnv()),
    storage: h.secrets.state(),
  }
}

/** The setting that `values` breaks the `needs` rule of, or undefined. */
function missingNeed(values: Record<string, string>, hasSecret: (flag: string) => boolean, processEnv: NodeJS.ProcessEnv): ServerSetting | undefined {
  const set = (s: ServerSetting) => systemValue(s, processEnv) !== undefined || (isSecret(s) ? hasSecret(s.flag) : !!values[s.flag] && values[s.flag] !== 'false')
  return SERVER_SETTINGS.find((s) => s.needs && !isRuntime(s) && values[s.flag] && values[s.flag] !== 'false' && !set(serverSetting(s.needs)!))
}

/** Saves `changes` by flag; null removes the saved value, so the server default applies. */
export async function saveServerSettings(h: ServerSettingsHost, changes: ServerSettingsChanges): Promise<SaveServerSettingsResult> {
  const locked = locks(h)
  const values = serverSettingValues(h.store.get())
  const secretChanges: [string, string | null][] = []
  const runtime: RuntimePatch = {}
  const deferred: RuntimePatch = {}
  let startupChanged = false
  const running = h.running()
  for (const [flag, raw] of Object.entries(changes)) {
    const s = serverSetting(flag)
    if (!s || !isEditable(s)) return { ok: false, reason: 'invalid', flag }
    if (locked[flag]) return { ok: false, reason: locked[flag].by === 'owner' ? 'owner' : 'locked', flag }
    const value = raw === '' ? null : raw
    if (value !== null && settingProblem(s, value)) return { ok: false, reason: 'invalid', flag }
    if (isRuntime(s)) {
      const key = s.option.runtimeKey!
      if (value !== null) runtime[key] = toRuntimeValue(s, value)
      else if (!running) runtime[key] = undefined
      else if (runtimeDefault(s) !== undefined) runtime[key] = runtimeDefault(s)
      else deferred[key] = undefined
    } else if (isSecret(s)) {
      secretChanges.push([flag, value])
    } else if ((values[flag] ?? null) !== value) {
      if (value === null) delete values[flag]
      else values[flag] = value
      startupChanged = true
    }
  }
  const changedSecrets = new Map(secretChanges)
  const hasSecret = (flag: string) => (changedSecrets.has(flag) ? changedSecrets.get(flag) !== null : h.secrets.has(settingSecret(flag)))
  const need = missingNeed(values, hasSecret, h.processEnv)
  if (need && Object.keys(changes).some((f) => f === need.flag || f === need.needs)) return { ok: false, reason: 'needs', flag: need.flag }

  // The runtime part first: when the server refuses it, nothing is saved.
  let next = false
  if (Object.keys(runtime).length > 0) {
    try {
      next = (await h.applyRuntime(runtime)) === 'next-start'
    } catch {
      return { ok: false, reason: 'server' }
    }
  }
  if (Object.keys(deferred).length > 0) h.deferRuntime(deferred)
  for (const [flag, value] of secretChanges) {
    const name = settingSecret(flag)
    if (value === null) {
      if (!h.secrets.has(name)) continue
      await h.secrets.delete(name)
    } else await h.secrets.set(name, value)
    startupChanged = true
  }
  if (startupChanged) {
    await h.store.update((c) => withServerSettingValues(c, values))
    h.launchChanged()
  }
  return { ok: true, view: serverSettingsView(h), nextStart: next || Object.keys(deferred).length > 0 }
}

const quote = (s: string) => (/^[\w./:=,@%+-]+$/.test(s) ? s : `'${s.replaceAll("'", "'\\''")}'`)

function commandText(envs: string[], args: string[]): string {
  const flags: string[] = []
  for (let i = 1; i < args.length; i++) {
    // The base arguments are pairs; the settings are --flag=value.
    if (!args[i].includes('=') && i + 1 < args.length && !args[i + 1].startsWith('--')) flags.push(`${args[i]} ${quote(args[++i])}`)
    else flags.push(quote(args[i]))
  }
  return [...envs.map((e) => `${e}='${MASK}' \\`), 'local-ai run \\', flags.map((f) => `  ${f}`).join(' \\\n')].join('\n')
}

/**
 * What the choices on screen amount to, with the changes not yet saved applied.
 * Credentials and the values of the user's variables are never included.
 */
export function commandPreview(h: ServerSettingsHost, changes: ServerSettingsChanges): CommandPreview {
  const values = serverSettingValues(h.store.get())
  const secrets = savedSettingSecrets(h.secrets)
  const view = serverSettingsView(h)
  const runtimeValues: Record<string, string> = {}
  for (const s of SERVER_SETTINGS) if (isEditable(s) && isRuntime(s) && view.values[s.flag] !== undefined) runtimeValues[s.flag] = view.values[s.flag]
  const runtimeSecrets = new Set(view.secretsSet.filter((f) => isRuntime(serverSetting(f)!)))
  for (const [flag, raw] of Object.entries(changes)) {
    const s = serverSetting(flag)
    if (!s || !isEditable(s)) continue
    const target = isRuntime(s) ? runtimeValues : isSecret(s) ? secrets : values
    if (raw === null || raw === '' || settingProblem(s, raw)) {
      delete target[flag]
      runtimeSecrets.delete(flag)
    } else if (isRuntime(s) && isSecret(s)) runtimeSecrets.add(flag)
    else target[flag] = raw
  }
  const launch = h.buildLaunch(values, secrets)
  const secretEnv = settingsLaunch({}, secrets, h.processEnv).env
  const envs = Object.keys(secretEnv)
  if (launch.env.LOCALAI_API_KEY) envs.unshift('LOCALAI_API_KEY')

  const runtime: Record<string, unknown> = {}
  const runtimeArgs: string[] = []
  const runtimeEnvs: string[] = []
  for (const s of SERVER_SETTINGS) {
    if (!isEditable(s) || !isRuntime(s)) continue
    if (isSecret(s)) {
      if (!runtimeSecrets.has(s.flag)) continue
      runtime[s.option.runtimeKey!] = MASK
      runtimeEnvs.push(envName(s)!)
      continue
    }
    const v = runtimeValues[s.flag]
    if (v === undefined) continue
    runtime[s.option.runtimeKey!] = toRuntimeValue(s, v)
    const items = s.option.type === 'list' ? listItems(v) : [v]
    runtimeArgs.push(...items.map((i) => `--${s.flag}=${i}`))
  }
  return {
    launcher: commandText(envs, launch.args),
    terminal: commandText([...envs, ...runtimeEnvs], [...launch.args, ...runtimeArgs]),
    runtime,
    variables: Object.keys(h.userEnv()),
    system: Object.keys(view.locked).filter((f) => view.locked[f].by === 'system').map((f) => envName(serverSetting(f)!)!),
  }
}
