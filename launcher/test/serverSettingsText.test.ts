import { describe, expect, it } from 'vitest'
import { SERVER_SETTINGS, SERVER_SETTINGS_EXCLUDED } from '../src/core/serverSettings'
import { S } from '../src/renderer/strings'

describe('the words of the server settings', () => {
  it('name every setting, group, choice and reason', () => {
    const missing = [
      ...SERVER_SETTINGS.filter((s) => !S.settingText[s.flag]?.label).map((s) => s.flag),
      ...SERVER_SETTINGS.filter((s) => s.section && !S.settingSections[s.section]).map((s) => s.section),
      ...SERVER_SETTINGS.flatMap((s) => (s.options ?? []).filter((v) => S.settingText[s.flag]?.options?.[v] === undefined).map((v) => `${s.flag}=${v}`)),
      ...Object.values(SERVER_SETTINGS_EXCLUDED).filter((id) => !S.settingExcluded[id]),
    ]
    expect(missing).toEqual([])
    expect(Object.keys(S.settingText).filter((f) => !SERVER_SETTINGS.some((s) => s.flag === f))).toEqual([])
  })
})
