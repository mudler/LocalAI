// What the server settings pages show, as pure functions of the view and the
// drafts. The rules of the values are in core/serverSettings.ts.
import {
  SERVER_SETTINGS,
  isEditable,
  isRuntime,
  isSecret,
  serverSetting,
  settingProblem,
  type ServerSetting,
  type SettingCategory,
} from '../core/serverSettings'
import type { ServerSettingsChanges, ServerSettingsView } from '../shared/types'
import { S } from './strings'

/** The value on screen: the draft, else the saved one. undefined means the server default. */
export function shownValue(s: ServerSetting, view: ServerSettingsView, drafts: ServerSettingsChanges): string | undefined {
  const lock = view.locked[s.flag]
  if (lock) return lock.value
  const d = drafts[s.flag]
  if (d !== undefined) return d ?? undefined
  return view.values[s.flag]
}

/** The position of a switch; an inverted setting reads positively. */
export function switchOn(s: ServerSetting, value: string | undefined): boolean {
  const on = ['true', '1', 't', 'yes'].includes((value ?? s.option.default ?? 'false').toLowerCase())
  return s.inverted ? !on : on
}

/** The option an enum shows as chosen. */
export function enumValue(s: ServerSetting, value: string | undefined): string {
  if (value !== undefined) return value
  const options = s.options?.map(([v]) => v) ?? []
  if (s.option.default !== undefined && options.includes(s.option.default)) return s.option.default
  return options.includes('') ? '' : (options[0] ?? '')
}

export function defaultText(s: ServerSetting): string {
  if (s.defaultText) return s.defaultText
  if (s.type === 'bool') return switchOn(s, undefined) ? S.server.on : S.server.off
  if (s.type === 'enum') return s.options?.find(([v]) => v === enumValue(s, undefined))?.[1] ?? ''
  const d = s.option.default
  return d && !d.includes('<') ? d : S.server.notSet
}

/** A value in words, for the review list. Credentials are never written out. */
export function describeValue(s: ServerSetting, value: string | null | undefined): string {
  if (value === null || value === undefined) return S.server.defaultIs(defaultText(s))
  if (isSecret(s)) return S.server.secretValue
  if (s.type === 'bool') return switchOn(s, value) ? S.server.on : S.server.off
  if (s.type === 'enum') return s.options?.find(([v]) => v === value)?.[1] ?? value
  return value.replaceAll('\n', ', ')
}

/** True when the setting has a value now, saved or drafted. */
function isSet(s: ServerSetting, view: ServerSettingsView, drafts: ServerSettingsChanges): boolean {
  if (view.locked[s.flag]) return true
  if (isSecret(s)) return drafts[s.flag] !== undefined ? !!drafts[s.flag] : view.secretsSet.includes(s.flag)
  const v = shownValue(s, view, drafts)
  return !!v && v !== 'false'
}

export function problemText(s: ServerSetting, view: ServerSettingsView, drafts: ServerSettingsChanges): string | undefined {
  const d = drafts[s.flag]
  if (d) {
    const p = settingProblem(s, d)
    if (p) return S.server.problems[p](s)
  }
  if (s.needs && isSet(s, view, drafts)) {
    const other = serverSetting(s.needs)!
    if (!isSet(other, view, drafts)) return S.server.alsoSet(other.label)
  }
  return undefined
}

export interface Protection {
  address: string
  apiKeySet: boolean
}

const isLoopback = (address: string) => /^(127\.|localhost:|\[::1\]:)/.test(address)

/** A one-line warning for a value with a safety cost, or undefined. */
export function warningText(s: ServerSetting, view: ServerSettingsView, drafts: ServerSettingsChanges, p: Protection): string | undefined {
  if (s.flag === 'address') {
    const auth = serverSetting('auth-enabled')!
    return !isLoopback(p.address) && !p.apiKeySet && !isSet(auth, view, drafts) ? S.server.warnings.open : undefined
  }
  if (!s.warning) return undefined
  const value = shownValue(s, view, drafts)
  switch (s.warning) {
    case 'csrf':
    case 'noscan':
    case 'getexempt':
      return switchOn(s, value) ? undefined : S.server.warnings[s.warning]
    case 'hostexec':
      return value === 'ask' || value === 'on' ? S.server.warnings.hostexec : undefined
    case 'blanket':
      return value && value !== 'off' ? S.server.warnings.blanket : undefined
    default:
      return switchOn(s, value) ? S.server.warnings[s.warning] : undefined
  }
}

/** The drafts that wait for a restart (or a Save while stopped): everything but runtime settings. */
export function startupDrafts(drafts: ServerSettingsChanges): ServerSettingsChanges {
  return Object.fromEntries(Object.entries(drafts).filter(([f]) => !isRuntime(serverSetting(f)!)))
}

/** The settings with a problem among the drafts and the ones that depend on them. */
export function draftErrors(view: ServerSettingsView, drafts: ServerSettingsChanges): ServerSetting[] {
  const touched = new Set(Object.keys(startupDrafts(drafts)))
  return SERVER_SETTINGS.filter((s) => isEditable(s) && !isRuntime(s) && (touched.has(s.flag) || (s.needs && touched.has(s.needs))) && problemText(s, view, drafts) !== undefined)
}

export function categorySettings(category: SettingCategory): ServerSetting[] {
  return SERVER_SETTINGS.filter((s) => s.category === category)
}

const SYNONYMS: Record<string, string> = {
  address: 'port bind listen lan network remote access',
  'max-active-backends': 'ram memory concurrency models loaded',
  'vram-budget': 'gpu memory',
  'tls-cert': 'https ssl certificate',
  'tls-key': 'https ssl',
  'tls-self-signed': 'https ssl',
  'context-size': 'ctx tokens window',
  'hf-token': 'huggingface download',
  'api-keys': 'password auth protect',
  'auth-enabled': 'login users accounts password',
  'chats-host-exec': 'shell bash terminal',
  threads: 'cpu cores',
  'smtp-host': 'email mail',
  'models-path': 'disk storage location',
}

/** The settings whose label, help, flag or variable contain every word of `query`. */
export function searchSettings(query: string): ServerSetting[] {
  const norm = (t: string) => t.toLowerCase().replaceAll(/[-_]/g, ' ')
  const words = norm(query.replace(/--|localai_/gi, '')).split(/\s+/).filter(Boolean)
  if (words.length === 0) return []
  return SERVER_SETTINGS.filter((s) => {
    const hay = norm([s.label, s.help, s.flag, ...(s.option.env ?? []), s.section ?? '', SYNONYMS[s.flag] ?? ''].join(' '))
    return words.every((w) => hay.includes(w))
  })
}
