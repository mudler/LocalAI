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

/**
 * The runtime keys the running server says the add-on owner holds. The settings
 * body holds API keys, so only the key names leave this function.
 */
export async function fetchOwnerSettings(endpoint: string, apiKey: string | undefined, fetchFn: typeof fetch = fetch): Promise<string[]> {
  const res = await fetchFn(`${endpoint}/api/settings`, {
    headers: { ...(apiKey ? { Authorization: `Bearer ${apiKey}` } : {}) },
    signal: AbortSignal.timeout(3_000),
  })
  if (!res.ok) throw new Error(`the server refused the settings (HTTP ${res.status})`)
  let body: unknown
  try {
    body = await res.json()
  } catch {
    throw new Error('the server settings answer is not valid JSON')
  }
  if (typeof body !== 'object' || body === null || Array.isArray(body)) throw new Error('the server settings answer is not a JSON object')
  const fields = body as Record<string, unknown>
  if (Array.isArray(fields.addon_owner_settings)) return fields.addon_owner_settings.filter((k): k is string => typeof k === 'string')
  if (fields.addon_host_settings_authority === 'owner_required') return ['auto_upgrade_addons']
  return []
}

/**
 * The changes that could not be sent yet: the server was starting. They are
 * kept in a file of mode 0600 (the destination, runtime_settings.json, holds
 * the same values), so quitting the app does not lose them.
 */
export class PendingRuntime {
  private patch: RuntimePatch = {}
  private writing: Promise<void> = Promise.resolve()

  constructor(private readonly file: string) {
    try {
      const saved = readRuntimeSettings(file) as { set?: RuntimePatch; remove?: string[] }
      Object.assign(this.patch, saved.set)
      for (const k of saved.remove ?? []) this.patch[k] = undefined
    } catch {
      // A damaged file holds nothing that can be applied.
    }
  }

  get(): RuntimePatch {
    return { ...this.patch }
  }

  add(patch: RuntimePatch): Promise<void> {
    Object.assign(this.patch, patch)
    return this.save()
  }

  /** Forgets the keys of `sent`, unless a newer value has replaced the sent one. */
  done(sent: RuntimePatch): Promise<void> {
    let changed = false
    for (const [k, v] of Object.entries(sent)) {
      if (k in this.patch && this.patch[k] === v) {
        delete this.patch[k]
        changed = true
      }
    }
    return changed ? this.save() : this.writing
  }

  private save(): Promise<void> {
    const set = Object.fromEntries(Object.entries(this.patch).filter(([, v]) => v !== undefined))
    const remove = Object.keys(this.patch).filter((k) => this.patch[k] === undefined)
    const empty = Object.keys(this.patch).length === 0
    const write = () => (empty ? fs.promises.rm(this.file, { force: true }) : writeFileAtomic(this.file, JSON.stringify({ set, remove }) + '\n'))
    this.writing = this.writing.then(write, write)
    return this.writing
  }
}
