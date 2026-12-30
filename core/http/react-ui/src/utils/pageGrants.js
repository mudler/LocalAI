// SPDX-License-Identifier: MIT
//
// The settings of a page's AI access ("What can this page use?"): the grants
// declared in page.json, the ones its owner published as the author, and the
// changes between them. Pure functions and one saver that takes the API as an
// argument, so the rules are tested without a server.

import { DEFAULT_LIMITS, GRANT_KINDS, MAX_DAILY_TOKENS, MAX_RATE_PER_MINUTE, grantKey, normalizeGrants } from './pageAi.js'

// One row per declared grant, with whether its author grant is published for
// the version of the page that runs now. A grant published for an earlier
// version (stale) works no more: its row is unpublished, so the owner can
// publish it again, and stale says why. A published grant that the page no
// longer declares stays listed (orphan) so the owner can revoke it.
export function grantRows(declared, published) {
  const pub = new Map((Array.isArray(published) ? published : []).map((p) => [grantKey(p), p]))
  const rows = normalizeGrants(declared).map((g) => {
    const p = g.mode === 'author' ? pub.get(grantKey(g)) || null : null
    return { ...g, key: grantKey(g), published: p && !p.stale ? p : null, stale: Boolean(p?.stale), orphan: false }
  })
  for (const [key, p] of pub) {
    if (!rows.some((r) => r.key === key)) rows.push({ kind: p.kind, ...(p.id ? { id: p.id } : {}), mode: 'author', limits: p.limits, key, published: p, stale: Boolean(p.stale), orphan: true })
  }
  return rows
}

// The chat grant of a page is its own switch ("Let this page chat with the
// assistant"); the other grants are the list of AI access.
export const CHAT_GRANT = Object.freeze({ kind: 'chat', mode: 'viewer' })
export const hasChat = (grants) => grants.some((g) => g.kind === 'chat')
export const withChat = (grants, on) => [...grants.filter((g) => g.kind !== 'chat'), ...(on ? [{ ...CHAT_GRANT }] : [])]

// The error key (under ai.settings.errors) of a grant that cannot be added, or ''.
export function grantProblem(grant, existing) {
  if (!GRANT_KINDS.includes(grant.kind)) return 'kind'
  if (grant.kind !== 'chat' && !String(grant.id || '').trim()) return 'id'
  if (existing.some((g) => grantKey(g) === grantKey({ ...grant, id: String(grant.id || '').trim() }))) return 'duplicate'
  if (grant.mode === 'author') {
    if (grant.kind === 'chat') return 'chatAuthor'
    const l = grant.limits || {}
    if (!Number.isInteger(l.rate_per_minute) || l.rate_per_minute < 1 || l.rate_per_minute > MAX_RATE_PER_MINUTE) return 'rate'
    if (!Number.isInteger(l.daily_tokens) || l.daily_tokens < 1 || l.daily_tokens > MAX_DAILY_TOKENS) return 'tokens'
  }
  return ''
}

export function newGrant({ kind, id, mode, rate, tokens }) {
  const g = { kind, ...(kind === 'chat' ? {} : { id: String(id || '').trim() }), mode }
  if (mode === 'author') {
    g.limits = {
      rate_per_minute: rate === '' || rate === undefined ? DEFAULT_LIMITS.rate_per_minute : Number(rate),
      daily_tokens: tokens === '' || tokens === undefined ? DEFAULT_LIMITS.daily_tokens : Number(tokens),
    }
  }
  return g
}

// page.json with its grants replaced. Every other field stays as it was; an
// empty list removes the field, which is a page with no AI.
export function metaWithGrants(text, grants) {
  let meta = {}
  if (String(text || '').trim() !== '') {
    meta = JSON.parse(text)
    if (!meta || typeof meta !== 'object' || Array.isArray(meta)) throw new Error('page.json is not an object')
  }
  if (grants.length) meta.grants = grants
  else delete meta.grants
  return `${JSON.stringify(meta, null, 2)}\n`
}

// Saves the declared grants into page.json and publishes again the author
// grants that were published before: a change of page.json is a new version of
// the page, and an author grant belongs to one version. Each publish names
// that version (the hash after the write), so the server refuses it (409)
// when the page changed again in between.
//
// page.json is code of the page: the page's own file route never writes it,
// so the owner's change goes through the files of the home (writeMeta). The
// write does not answer the page's hash; the grants route read right after it
// does.
//
//   api   { read(name, path), writeMeta(name, content, base), grants(name), publishGrant(name, grant) }
//   publish  the grants to publish again (author grants with their limits)
export async function saveGrants(api, name, grants, publish = []) {
  let text = ''
  let version = 0
  try {
    const f = await api.read(name, 'page.json')
    text = f.content
    version = f.version || 0
  } catch (e) {
    if (e?.status !== 404) throw e
  }
  await api.writeMeta(name, metaWithGrants(text, grants), version)
  if (publish.length === 0) return
  const { hash } = await api.grants(name)
  for (const g of publish) await api.publishGrant(name, publishBody(g, hash))
}

// The body of a publish: the grant, its limits and the version of the page the
// owner saw.
export const publishBody = (g, hash) => ({ kind: g.kind, id: g.id || '', limits: g.limits, ...(hash ? { hash } : {}) })
