// The server settings with their words: core/serverSettings.ts says what each
// setting is, strings.ts says what it is called.
import { SERVER_SETTINGS, type ServerSetting } from '../core/serverSettings'
import { S } from './strings'

export interface UiSetting extends ServerSetting {
  label: string
  help: string
  unit?: string
  defaultText?: string
  /** The name of the group an advanced setting is revealed with. */
  group?: string
  /** [value, label] of an enum. */
  choices?: readonly (readonly [string, string])[]
}

export const UI_SETTINGS: readonly UiSetting[] = SERVER_SETTINGS.map((s) => {
  const t = S.settingText[s.flag] ?? { label: s.flag, help: '' }
  return {
    ...s,
    label: t.label,
    help: t.help,
    unit: t.unit,
    defaultText: t.defaultText,
    group: s.section && S.settingSections[s.section],
    choices: s.options?.map((v) => [v, t.options?.[v] ?? v] as const),
  }
})

const byFlag = new Map(UI_SETTINGS.map((s) => [s.flag, s]))
export const uiSetting = (flag: string): UiSetting | undefined => byFlag.get(flag)
