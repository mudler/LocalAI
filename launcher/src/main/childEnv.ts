// Builds the environment of the LocalAI server process. No Electron import.
//
// The launcher runs inside Electron and, when packaged, inside an AppImage.
// Both set variables that must not leak into the server: a library path that
// points into the mounted image, ELECTRON_RUN_AS_NODE (which turns any
// Electron binary into a plain Node), and the AppImage bookkeeping variables.
// The lists live in shared/envVars.ts, because the Settings screen checks
// names against them too.
import { existsSync } from 'node:fs'
import { envNameProblem, isControlledName, isStrippedName } from '../shared/envVars'

/** Homebrew's program folders: Apple Silicon first, then Intel. */
export const HOMEBREW_BIN_DIRS: readonly string[] = ['/opt/homebrew/bin', '/opt/homebrew/sbin', '/usr/local/bin', '/usr/local/sbin']

/**
 * The PATH of the server. A program started from the Dock or Finder gets a
 * minimal PATH, so tools that Homebrew installs (ffmpeg, for one) are not
 * found. The result lists, without duplicates and in this order:
 *   1. the folders the user set as PATH in Settings (they extend, never replace),
 *   2. the PATH the launcher inherited,
 *   3. on macOS, the Homebrew folders that exist (appended, so they never
 *      shadow a program that the inherited PATH already provides).
 * Empty entries are dropped. `exists` is injected so the rule can be tested.
 */
export function buildSearchPath(opts: {
  platform: NodeJS.Platform
  inherited?: string
  user?: string
  exists?: (dir: string) => boolean
}): string {
  const sep = opts.platform === 'win32' ? ';' : ':'
  const exists = opts.exists ?? existsSync
  const split = (v?: string) => (v ?? '').split(sep).filter((d) => d !== '')
  const brew = opts.platform === 'darwin' ? HOMEBREW_BIN_DIRS.filter((d) => exists(d)) : []
  const seen = new Set<string>()
  const out: string[] = []
  for (const d of [...split(opts.user), ...split(opts.inherited), ...brew]) {
    if (seen.has(d)) continue
    seen.add(d)
    out.push(d)
  }
  return out.join(sep)
}

export function isStrippedVar(name: string, platform: NodeJS.Platform = process.platform): boolean {
  return isStrippedName(name, platform === 'win32')
}

/**
 * Copy `base` without launcher-only variables and without the variables the
 * launcher controls, then apply `user` (the user's variables from Settings),
 * then `launcher` (what the launcher sets from typed settings, such as the
 * API key). A user variable whose name the launcher strips or controls is
 * skipped: Settings refuses such a name, and an old config may still hold
 * one.
 *
 * On Windows names have no case: `Path` is PATH and `api_key` is API_KEY.
 * The rules then match in any case, and a later layer replaces a name of an
 * earlier one whatever its case, so the server never gets two spellings of
 * one variable.
 *
 * PATH is built by buildSearchPath: the user's PATH extends the inherited one
 * and, on macOS, the Homebrew folders are appended. `exists` tells whether a
 * folder exists (injected for tests).
 */
export function buildChildEnv(
  base: NodeJS.ProcessEnv,
  user: Record<string, string> = {},
  launcher: Record<string, string> = {},
  platform: NodeJS.Platform = process.platform,
  exists: (dir: string) => boolean = existsSync,
): Record<string, string> {
  const win = platform === 'win32'
  const env: Record<string, string> = {}
  const isPathName = (k: string) => (win ? k.toUpperCase() : k) === 'PATH'
  let inheritedPath: string | undefined
  let inheritedPathName: string | undefined
  let userPath: string | undefined
  const set = (k: string, v: string) => {
    if (win) {
      const upper = k.toUpperCase()
      for (const old of Object.keys(env)) if (old !== k && old.toUpperCase() === upper) delete env[old]
    }
    env[k] = v
  }
  for (const [k, v] of Object.entries(base)) {
    if (v === undefined || isStrippedVar(k, platform)) continue
    if (isControlledName(k, win)) continue
    if (isPathName(k)) {
      inheritedPath = v
      inheritedPathName = k
      continue
    }
    set(k, v)
  }
  for (const [k, v] of Object.entries(user)) {
    if (envNameProblem(k, win) !== undefined) continue
    if (isPathName(k)) userPath = v
    else set(k, v)
  }
  for (const [k, v] of Object.entries(launcher)) set(k, v)
  const searchPath = buildSearchPath({ platform, inherited: inheritedPath, user: userPath, exists })
  if (searchPath !== '') set(inheritedPathName ?? 'PATH', searchPath)
  return env
}
