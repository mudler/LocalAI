// The server options as launcher settings. serverOptions.generated.json comes
// from the CLI of the server (core/cli/launcher_options_test.go) and says how
// each option reaches it; serverSettingsCatalog.ts says where it appears.
// Portable: no Node or Electron import.
//
// Rules:
// - A startup setting is saved by the launcher and passed at the next start:
//   as a flag, or in the environment when it is a credential.
// - A runtime setting is saved by the server (runtime_settings.json). It is
//   never passed as a flag or a variable, since both win over that file and
//   would lock the setting in the web app.
// - Only what the user changed is saved, so a new server default reaches them.
import generated from './serverOptions.generated.json'
import { SERVER_SETTINGS_CATALOG, SERVER_SETTINGS_EXCLUDED } from './serverSettingsCatalog'

export interface ServerOption {
  flag: string
  env?: string[]
  type: string
  default?: string
  splitsCommas?: boolean
  hidden?: boolean
  group?: string
  help: string
  secret?: boolean
  runtimeKey?: string
  inverted?: boolean
}

export type SettingType = 'bool' | 'int' | 'float' | 'text' | 'url' | 'hostport' | 'dur' | 'size' | 'enum' | 'list' | 'json' | 'file' | 'dir' | 'secret' | 'managed'

export type SettingWarning = 'csrf' | 'public' | 'noscan' | 'opaque' | 'getexempt' | 'evict' | 'sharedcache' | 'hostexec' | 'blanket'

export type SettingCategory = 'access' | 'signin' | 'models' | 'performance' | 'chats' | 'addons' | 'knowledge' | 'storage' | 'diagnostics'

export interface ServerSettingEntry {
  flag: string
  category: SettingCategory
  label: string
  help: string
  type: SettingType
  /** Set for an advanced setting: the group it is revealed with. */
  section?: string
  options?: readonly (readonly [string, string])[]
  /** The switch reads positively: on means the flag is false. */
  inverted?: boolean
  min?: number
  max?: number
  unit?: string
  example?: string
  defaultText?: string
  /** Another setting that must be set when this one is. */
  needs?: string
  warning?: SettingWarning
  /** The launcher already has this setting, outside server_settings. */
  bound?: 'address' | 'modelsPath' | 'backendsPath' | 'dataFolder' | 'logLevel'
  /** Another part of the launcher owns the value. */
  managed?: 'apiKey' | 'registry' | 'devBackends'
}

export interface ServerSetting extends ServerSettingEntry {
  option: ServerOption
}

const OPTIONS = new Map((generated as ServerOption[]).map((o) => [o.flag, o]))

export const SERVER_SETTINGS: readonly ServerSetting[] = SERVER_SETTINGS_CATALOG.map((e) => {
  const option = OPTIONS.get(e.flag)
  if (!option) throw new Error(`no server option --${e.flag}`)
  return { ...e, option }
})

const BY_FLAG = new Map(SERVER_SETTINGS.map((s) => [s.flag, s]))

export function serverSetting(flag: string): ServerSetting | undefined {
  return BY_FLAG.get(flag)
}

export { SERVER_SETTINGS_EXCLUDED }

/** True for a setting the user edits here and the launcher or the server saves under its flag. */
export function isEditable(s: ServerSetting): boolean {
  return !s.bound && !s.managed
}

export const isRuntime = (s: ServerSetting): boolean => s.option.runtimeKey !== undefined && !s.managed
export const isSecret = (s: ServerSetting): boolean => s.option.secret === true

/** The first variable the server reads this option from. */
export const envName = (s: ServerSetting): string | undefined => s.option.env?.[0]

/** The editable setting that owns a variable name, if any. */
export function settingForEnv(name: string, ignoreCase = false): ServerSetting | undefined {
  const n = ignoreCase ? name.toUpperCase() : name
  return SERVER_SETTINGS.find((s) => isEditable(s) && s.option.env?.includes(n))
}

// ---- values ------------------------------------------------------------------
// A value is a string, as a form holds it: "true" or "false" for a switch, one
// item per line for a list. It is the value of the flag, not of the switch.

export const MAX_SETTING_VALUE = 32 * 1024

export type SettingProblem = 'hostport' | 'duration' | 'int' | 'min' | 'max' | 'float' | 'size' | 'url' | 'json' | 'enum' | 'bool' | 'length' | 'line'

export function settingProblem(s: ServerSettingEntry, value: string): SettingProblem | undefined {
  if (value.length > MAX_SETTING_VALUE || value.includes('\u0000')) return 'length'
  if (value === '') return undefined
  if (s.type !== 'list' && s.type !== 'json' && /[\r\n]/.test(value)) return 'line'
  switch (s.type) {
    case 'bool':
      return value === 'true' || value === 'false' ? undefined : 'bool'
    case 'int':
      if (!/^-?\d+$/.test(value)) return 'int'
      if (s.min !== undefined && Number(value) < s.min) return 'min'
      return s.max !== undefined && Number(value) > s.max ? 'max' : undefined
    case 'float':
      return /^\d*\.?\d+$/.test(value) && Number(value) <= 1 ? undefined : 'float'
    case 'hostport': {
      const m = /^(\[[^\]\s]*\]|[^:\s]*):(\d+)$/.exec(value)
      return m && Number(m[2]) >= 1 && Number(m[2]) <= 65535 ? undefined : 'hostport'
    }
    case 'dur':
      return value === '0' || /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/.test(value) ? undefined : 'duration'
    case 'size':
      return /^(\d+(\.\d+)?\s?(%|[KMGT]i?B))$/i.test(value) ? undefined : 'size'
    case 'url':
      return /^[a-z][a-z0-9+.-]*:\/\/[^\s/]+/i.test(value) ? undefined : 'url'
    case 'json':
      try {
        return Array.isArray(JSON.parse(value)) ? undefined : 'json'
      } catch {
        return 'json'
      }
    case 'enum':
      return s.options?.some(([v]) => v === value) ? undefined : 'enum'
    default:
      return undefined
  }
}

export const listItems = (value: string): string[] => value.split('\n').map((l) => l.trim()).filter(Boolean)

/** The value as runtime_settings.json and /api/settings hold it. */
export function toRuntimeValue(s: ServerSetting, value: string): unknown {
  if (s.option.type === 'bool') return (value === 'true') !== (s.option.inverted === true)
  if (s.option.type === 'int' || s.option.type === 'float') return Number(value)
  if (s.option.type === 'list') return listItems(value)
  if (s.type === 'json') return JSON.parse(value) as unknown
  return value
}

/** The form value of a saved runtime field; undefined when the file does not set it. */
export function fromRuntimeValue(s: ServerSetting, v: unknown): string | undefined {
  if (v === undefined || v === null) return undefined
  if (s.option.type === 'bool') return typeof v === 'boolean' ? String(v !== (s.option.inverted === true)) : undefined
  if (Array.isArray(v)) {
    if (v.length === 0) return undefined
    return v.every((x) => typeof x === 'string') ? v.join('\n') : JSON.stringify(v)
  }
  if (typeof v === 'object') return JSON.stringify(v)
  return v === '' ? undefined : String(v)
}

/**
 * What to post to a running server to undo a change, or undefined when the
 * server has no value that means "the default": the key is then removed from
 * the file before the next start.
 */
export function runtimeDefault(s: ServerSetting): unknown {
  const d = s.option.default
  if (s.option.type === 'bool') return toRuntimeValue(s, d === 'true' ? 'true' : 'false')
  if (d === undefined || d === '' || d === '0' || s.type === 'json') return undefined
  return toRuntimeValue(s, d)
}
