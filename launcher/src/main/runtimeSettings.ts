// The server's runtime_settings.json, the file behind the web app's Settings.
// No Electron import.
//
// A runtime setting must never reach the server as a flag or a variable: both
// win over this file at every start, so a later change in the web app would be
// lost. While the server runs the launcher posts the change to
// /api/settings and never writes the file, because the server writes it too.
// While the server is stopped the launcher merges the change into the file.
import fs from 'node:fs'
import path from 'node:path'
import { writeFileAtomic } from './secretStore'

/** A change to runtime settings. `undefined` removes the key from the file. */
export type RuntimePatch = Record<string, unknown>

export function runtimeSettingsFile(dataFolder: string): string {
  return path.join(dataFolder, 'configuration', 'runtime_settings.json')
}

/** The saved settings; a missing or empty file has none. Throws when the file is not a JSON object. */
export function readRuntimeSettings(file: string): Record<string, unknown> {
  let text: string
  try {
    text = fs.readFileSync(file, 'utf8')
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === 'ENOENT') return {}
    throw e
  }
  if (text.trim() === '') return {}
  const v: unknown = JSON.parse(text)
  if (typeof v !== 'object' || v === null || Array.isArray(v)) throw new Error('runtime_settings.json is not a JSON object')
  return v as Record<string, unknown>
}

/** Merges `patch` into the file, keeping every other key. A file that cannot be read is left alone. */
export async function mergeRuntimeSettings(file: string, patch: RuntimePatch): Promise<void> {
  const out = readRuntimeSettings(file)
  for (const [k, v] of Object.entries(patch)) {
    if (v === undefined) delete out[k]
    else out[k] = v
  }
  await writeFileAtomic(file, JSON.stringify(out, null, 2) + '\n')
}

/** Sends `patch` to the running server. Throws when the server refuses it; the message holds no value. */
export async function postRuntimeSettings(endpoint: string, apiKey: string | undefined, patch: RuntimePatch, fetchFn: typeof fetch = fetch): Promise<void> {
  const res = await fetchFn(`${endpoint}/api/settings`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(apiKey ? { Authorization: `Bearer ${apiKey}` } : {}) },
    body: JSON.stringify(patch),
    signal: AbortSignal.timeout(15_000),
  })
  if (!res.ok) throw new Error(`the server refused the settings (HTTP ${res.status})`)
}
