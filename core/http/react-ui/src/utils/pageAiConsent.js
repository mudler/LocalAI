// SPDX-License-Identifier: MIT
//
// What the person allowed a page to use, kept in this browser against the
// version of the page (its content hash). A page whose code changed is asked
// again. The server checks every call too (the declaration, the hash header,
// the author's grant); this record only decides whether the host starts the
// page with its AI switched on.

const STORE = 'localai.page-ai-consent'

function load(storage) {
  try {
    const v = JSON.parse(storage?.getItem(STORE) || '{}')
    return v && typeof v === 'object' && !Array.isArray(v) ? v : {}
  } catch {
    return {}
  }
}

// The key names the page by where it lives, never by its title.
export const ownPageKey = (name) => `own:${name}`
export const sharedPageKey = (folder, name) => `shared:${folder}/${name}`

// 'allowed' for this version, 'changed' when an earlier version was allowed,
// 'none' when nothing was.
export function consentState(storage, key, hash) {
  const seen = load(storage)[key]
  if (typeof seen !== 'string') return 'none'
  return seen === (hash || '') ? 'allowed' : 'changed'
}

export function allowAi(storage, key, hash) {
  const all = load(storage)
  all[key] = hash || ''
  try { storage?.setItem(STORE, JSON.stringify(all)) } catch { /* storage is full or off: the choice lasts until reload */ }
}

export function forgetAi(storage, key) {
  const all = load(storage)
  delete all[key]
  try { storage?.setItem(STORE, JSON.stringify(all)) } catch { /* as above */ }
}
