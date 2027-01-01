import { themesFromApps } from './addonThemes.js'

// readAddonThemes asks the owner for the apps list and keeps the themes that
// are turned on and valid. It answers {list} on success and {list: [], gone:
// true} when add-ons are off or not for this person, so a theme the person
// had chosen falls back; any other failure answers {failed: true} and the
// caller keeps what it has. `fetchImpl` and `url` are the parts a test
// replaces.
export async function readAddonThemes({ fetchImpl = globalThis.fetch, url = '/api/addons/apps', signal } = {}) {
  let res
  try {
    res = await fetchImpl(url, { signal, headers: { Accept: 'application/json' } })
  } catch {
    return { failed: true }
  }
  if ([401, 403, 404, 503].includes(res.status)) return { list: [], gone: true }
  if (!res.ok) return { failed: true }
  let body
  try { body = await res.json() } catch { return { failed: true } }
  return { list: themesFromApps(body?.apps) }
}
