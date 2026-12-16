// How saved startup settings reach the server process. Portable.
import { SERVER_SETTINGS, envName, isEditable, isRuntime, isSecret, listItems, settingProblem, type ServerSetting } from './serverSettings'

export interface SettingsLaunch {
  /** Flags to add, as --flag=value. They replace the same flag in the base arguments. */
  args: string[]
  /** Variables for the credentials: an argument can be read by every user with ps. */
  env: Record<string, string>
  /** The flags of `args`, to drop from the base arguments. */
  flags: Set<string>
}

/** True when the system environment sets the option: the launcher cannot override it. */
export function systemValue(s: ServerSetting, processEnv: Record<string, string | undefined>): string | undefined {
  for (const n of s.option.env ?? []) {
    const v = processEnv[n]
    if (v !== undefined && v !== '') return v
  }
  return undefined
}

/**
 * `values` are the saved plain settings by flag, `secrets` the saved
 * credentials. Runtime settings, values that do not validate and options the
 * system environment sets are left out.
 */
export function settingsLaunch(values: Record<string, string>, secrets: Record<string, string>, processEnv: Record<string, string | undefined>): SettingsLaunch {
  const out: SettingsLaunch = { args: [], env: {}, flags: new Set() }
  for (const s of SERVER_SETTINGS) {
    if (!isEditable(s) || isRuntime(s)) continue
    const value = isSecret(s) ? secrets[s.flag] : values[s.flag]
    if (value === undefined || value === '' || systemValue(s, processEnv) !== undefined) continue
    if (isSecret(s)) {
      const env = envName(s)
      if (env) out.env[env] = value
      continue
    }
    if (settingProblem(s, value)) continue
    out.flags.add(s.flag)
    if (s.option.type === 'bool') out.args.push(`--${s.flag}=${value}`)
    else if (s.option.type === 'list') {
      for (const item of listItems(value)) {
        // The server splits a list value at commas unless the flag says otherwise.
        out.args.push(`--${s.flag}=${s.option.splitsCommas === false ? item : item.replaceAll(',', '\\,')}`)
      }
    } else out.args.push(`--${s.flag}=${value}`)
  }
  return out
}
