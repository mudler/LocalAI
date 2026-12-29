// Pure state helpers for the reusable catalog views. No React, no DOM and no
// network: the node unit tests import this file directly.

// The page size of a catalog listing. The owner caps a page at 100.
export const PAGE_SIZE = 24

const SOURCE_ID = /^[a-z][a-z0-9-]{0,63}$/
// A credential reference is the name of a credential the owner configured.
const REFERENCE = /^[a-z][a-z0-9-]{0,63}$/

// A query is what the URL carries: free text, one library and a 1-based page.
export function normalizeQuery(raw = {}) {
  const page = Number.parseInt(raw.page, 10)
  return {
    text: typeof raw.text === 'string' ? raw.text.trim().slice(0, 256) : '',
    sourceId: typeof raw.sourceId === 'string' && SOURCE_ID.test(raw.sourceId) ? raw.sourceId : '',
    page: Number.isFinite(page) && page > 1 ? page : 1,
  }
}

export function queryToOffset(query, pageSize = PAGE_SIZE) {
  return (normalizeQuery(query).page - 1) * pageSize
}

export function totalPages(total, pageSize = PAGE_SIZE) {
  return Math.max(1, Math.ceil((Number(total) || 0) / pageSize))
}

// Two queries that ask the same question have the same key, so a re-render
// with an equal query does not search again.
export function queryKey(query) {
  const q = normalizeQuery(query)
  return JSON.stringify([q.text, q.sourceId, q.page])
}

// The URL form of a query: empty values are left out.
export function queryToParams(query) {
  const q = normalizeQuery(query)
  const out = {}
  if (q.text) out.q = q.text
  if (q.sourceId) out.source = q.sourceId
  if (q.page > 1) out.page = String(q.page)
  return out
}

export function paramsToQuery(get) {
  return normalizeQuery({ text: get('q') || '', sourceId: get('source') || '', page: get('page') || '1' })
}

// ---- Operation identity ----------------------------------------------------

// One fresh identifier per user action. The caller keeps it across retries of
// the same action and drops it only when the action reached a final answer.
export function newOperationId(cryptoLike = globalThis.crypto) {
  if (cryptoLike && typeof cryptoLike.randomUUID === 'function') return cryptoLike.randomUUID()
  const bytes = new Uint8Array(16)
  if (cryptoLike && typeof cryptoLike.getRandomValues === 'function') cryptoLike.getRandomValues(bytes)
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

// Remembers the operation ID of each pending user action. The same action key
// gives the same ID until `done` is called, so a retry replays the operation
// and never becomes a second one.
export function createOperationBook(makeId = newOperationId) {
  const ids = new Map()
  return {
    idFor(key) {
      if (!ids.has(key)) ids.set(key, makeId())
      return ids.get(key)
    },
    has: key => ids.has(key),
    done: key => { ids.delete(key) },
    size: () => ids.size,
  }
}

// ---- Errors ----------------------------------------------------------------

// The server is the authority. A response is one of a few kinds and the page
// treats each kind the same everywhere:
//   auth             401, sign in again
//   denied           403, the server refused; nothing was done
//   invalid          400, the request was malformed
//   unknown_outcome  503 with type outcome_unknown; poll the operation, never
//                    submit a new one
//   unavailable      any other 503 or an unexpected status
export function classifyResponse(status, body) {
  const err = body && typeof body === 'object' ? body.error : null
  const type = err && typeof err === 'object' ? err.type : ''
  const message = err && typeof err === 'object' && typeof err.message === 'string' ? err.message : ''
  if (status === 401) return { kind: 'auth', status, message }
  if (status === 403) return { kind: 'denied', status, message, type, blockedBy: err?.blockedBy || '' }
  if (status === 400) return { kind: 'invalid', status, message, type }
  // The typed answers of the resource management routes.
  if (status === 409 && type === 'stale') return { kind: 'stale', status, message, type }
  if (status === 409 && type === 'sharing_disabled') return { kind: 'sharing_disabled', status, message, type }
  if (status === 404 && type === 'not_selected') return { kind: 'not_selected', status, message, type }
  // The owner does not know the operation: it is gone, or it was never this
  // user's. This is not a refusal of the role.
  if (status === 404 && type === 'operation_not_found') return { kind: 'operation_not_found', status, message, type }
  if (status === 503 && type === 'outcome_unknown') {
    return { kind: 'unknown_outcome', status, message, operationId: typeof err.operationId === 'string' ? err.operationId : '' }
  }
  // The owner is up but did not answer in time (an upgrade runs on it). The
  // page keeps what it shows and asks again; this is never "no add-ons".
  if (status === 503 && type === 'owner_busy') return { kind: 'busy', status, message, type }
  return { kind: 'unavailable', status, message }
}

// ---- Polling ---------------------------------------------------------------

export const POLL_BASE_MS = 5000
export const POLL_MAX_MS = 60000
export const POLL_HIDDEN_MS = 30000

// The delay before the next refresh: a steady cadence, longer in a hidden tab
// and doubling with every failure up to a bound.
export function pollDelay(failures = 0, hidden = false) {
  const base = hidden ? POLL_HIDDEN_MS : POLL_BASE_MS
  if (!failures) return base
  return Math.min(POLL_MAX_MS, base * 2 ** Math.min(failures, 8))
}

// ---- Libraries -------------------------------------------------------------

export function slugify(text) {
  const slug = String(text || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 64)
  return /^[a-z]/.test(slug) ? slug : (slug ? `lib-${slug}`.slice(0, 64) : '')
}

// An add-on library is an http(s) index or an oci:// artifact. A registry
// reference is not a URL (it may end in a tag or a digest), so it is checked
// by its shape only and the server parses it.
function libraryAddressError(address) {
  const oci = /^oci:\/\/(.*)$/i.exec(address)
  if (oci) {
    if (!oci[1] || /[\s\u0000-\u001f\u007f]/.test(oci[1])) return 'url'
    if (oci[1].split('/')[0].includes('@')) return 'urlCredentials'
    return /[?#]/.test(oci[1]) ? 'urlQuery' : ''
  }
  let url = null
  try { url = new URL(address) } catch { url = null }
  if (!url || (url.protocol !== 'https:' && url.protocol !== 'http:')) return 'url'
  if (url.username || url.password) return 'urlCredentials'
  return url.search || url.hash ? 'urlQuery' : ''
}

// What the editor can know before it asks the server. The server decides.
// Returns a map from field to an error code; an empty map means "send it".
export function validateSourceDraft(draft = {}) {
  const errors = {}
  if (!SOURCE_ID.test(draft.id || '')) errors.id = 'id'
  const name = String(draft.name || '').trim()
  if (!name || name.length > 256) errors.name = 'name'
  // A backend or model source may name a gallery index (a github: or oci:
  // address, a query string). The server checks the address for its format.
  if (draft.kind && draft.kind !== 'addon') {
    if (!String(draft.url || '').trim()) errors.url = 'urlEmpty'
    if (!mirrorsValid(draft.mirrors)) errors.mirrors = 'mirrors'
    return errors
  }
  const urlError = libraryAddressError(String(draft.url || '').trim())
  if (urlError) errors.url = urlError
  const ref = String(draft.authReference || '').trim()
  if (ref && !REFERENCE.test(ref)) errors.authReference = 'reference'
  if (!redirectHostsValid(draft.redirectHosts)) errors.redirectHosts = 'redirectHosts'
  if (draft.requireSignature) {
    if (!String(draft.issuer || '').trim()) errors.issuer = 'required'
    // A signer is named exactly or by a pattern (backend libraries), not both.
    const exact = String(draft.identity || '').trim()
    const pattern = String(draft.identityRegex || '').trim()
    if (!exact && !pattern) errors.identity = 'required'
    else if (exact && pattern) errors.identityRegex = 'either'
    // The repository the signature was made for, compared exactly with the
    // signing certificate. The server applies the same https rule.
    const repo = String(draft.sourceRepository || '').trim()
    if (repo && !httpsAddress(repo)) errors.sourceRepository = 'sourceRepository'
  }
  return errors
}

// The wire form of a library. The editor sends a reference by name and never a
// secret; a field the owner did not configure is dropped here.
function httpsAddress(value) {
  try {
    const u = new URL(value)
    return u.protocol === 'https:' && Boolean(u.host)
  } catch {
    return false
  }
}

export function draftToSource(draft) {
  const source = {
    id: draft.id,
    name: String(draft.name).trim(),
    url: String(draft.url).trim(),
    enabled: Boolean(draft.enabled),
    policy: { requireSignature: Boolean(draft.requireSignature) },
  }
  if (draft.requireSignature) {
    source.policy.issuer = String(draft.issuer).trim()
    const exact = String(draft.identity || '').trim()
    const pattern = String(draft.identityRegex || '').trim()
    if (exact) source.policy.identity = exact
    if (pattern) source.policy.identityRegex = pattern
    const repo = String(draft.sourceRepository || '').trim()
    if (repo) source.policy.sourceRepository = repo
  }
  const ref = String(draft.authReference || '').trim()
  if (ref) source.authReference = ref
  // Sent when there are hosts, or to clear the ones the source had: a save
  // without the field keeps them.
  const hosts = mirrorList(draft.redirectHosts)
  if (hosts.length || draft.hadRedirectHosts) source.redirectHosts = hosts
  // Only an existing opt-in is carried; the editor cannot create one.
  if (draft.allowLoopbackHTTP) source.allowLoopbackHTTP = true
  return source
}

export function sourceToDraft(source = {}) {
  return {
    kind: sourceKind(source),
    format: source.format === 'gallery' ? 'gallery' : 'library',
    id: source.id || '',
    name: source.name || '',
    url: source.url || '',
    enabled: source.enabled !== false,
    requireSignature: Boolean(source.policy?.requireSignature),
    issuer: source.policy?.issuer || '',
    identity: source.policy?.identity || '',
    identityRegex: source.policy?.identityRegex || '',
    sourceRepository: source.policy?.sourceRepository || '',
    authReference: source.authReference || '',
    allowLoopbackHTTP: Boolean(source.allowLoopbackHTTP),
    mirrors: (source.mirrors || []).join('\n'),
    redirectHosts: (source.redirectHosts || []).join('\n'),
    hadRedirectHosts: Boolean(source.redirectHosts?.length),
  }
}

// ---- Library sources of all kinds ------------------------------------------

export const SOURCE_KINDS = ['addon', 'backend', 'model']

// The kind of a source as listed. A record with no kind is an add-on source.
export function sourceKind(source) {
  return SOURCE_KINDS.includes(source?.kind) ? source.kind : 'addon'
}

// The sources the add-on catalog searches: on, not removed, in the library
// shape, and of the add-on kind. Backend and model sources are read by their
// own pages; neither can answer an add-on search.
export function searchableSources(list = []) {
  return list.filter(s => s.enabled && !s.removed && !s.suspended && sourceKind(s) === 'addon' && s.format !== 'gallery')
}

// A source filter outlives the list it came from in the URL. Keep it only when
// the add-on catalog still offers that source.
export function liveSourceId(sourceId, sources = []) {
  return sourceId && sources.some(s => s.id === sourceId) ? sourceId : ''
}

// The list the Libraries tab shows for one kind filter ('all' shows every
// kind). Kind and id order is the server's, so the list does not jump.
export function filterSources(list = [], kind = 'all') {
  return kind === 'all' ? list : list.filter(s => sourceKind(s) === kind)
}

export function countByKind(list = []) {
  const counts = { all: list.length, addon: 0, backend: 0, model: 0 }
  for (const s of list) counts[sourceKind(s)] += 1
  return counts
}

// What the tab says about a source, from its flags. One state per source:
//   removed    a shipped default the user removed (a tombstone)
//   suspended  a shipped default while the official libraries are off
//   disabled   turned off by the user
//   enabled    read by the host
export function sourceState(source) {
  if (source?.removed) return 'removed'
  if (source?.suspended) return 'suspended'
  return source?.enabled ? 'enabled' : 'disabled'
}

// The sources the host reads a refresh state for: only the add-on catalog
// fetches an index; a gallery-format source is read by the gallery readers.
export function canRefresh(source) {
  return sourceState(source) === 'enabled' && source.format !== 'gallery' && sourceKind(source) !== 'model'
}

// The body that adds a backend or model source. An add-on source keeps its own
// form, which carries a policy and a credential reference.
export function draftToLibrarySource(draft) {
  const body = {
    kind: draft.kind,
    url: String(draft.url).trim(),
    name: String(draft.name || '').trim(),
    format: draft.format === 'gallery' ? 'gallery' : 'library',
  }
  const id = String(draft.id || '').trim()
  if (id) body.id = id
  const mirrors = mirrorList(draft.mirrors)
  if (mirrors.length) body.mirrors = mirrors
  return body
}

// The library a listing row says it comes from: the gallery field of a model
// or backend row is the library source's name, and a backend installed from a
// library is named "library:<id>". A row with no such field belongs to no
// library.
export function rowInSource(row, source) {
  if (!source) return true
  const g = row && row.gallery
  const name = typeof g === 'string' ? g : g && g.name
  if (!name) return false
  return name === source.name || name === source.id || name === `library:${source.id}`
}

// The rows of one library, or every row when no source is picked.
export function filterRowsBySource(rows = [], source = null) {
  return source ? rows.filter(r => rowInSource(r, source)) : rows
}

// Mirrors are typed one per line. The list drops blank lines and spaces around
// each address.
export function mirrorList(text) {
  return String(text || '').split('\n').map(l => l.trim()).filter(Boolean)
}

export const MAX_MIRRORS = 8
const MIRROR_FORM = /^(https?:\/\/|github:|oci:\/\/|file:\/\/)\S+$/i

const MAX_REDIRECT_HOSTS = 8
const HOST_NAME = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$/i

// The server applies the same rule: plain host names, one per line.
function redirectHostsValid(text) {
  const list = mirrorList(text)
  return list.length <= MAX_REDIRECT_HOSTS && list.every(h => h.length <= 253 && HOST_NAME.test(h))
}

// The server checks the same forms; this only saves a round trip.
export function mirrorsValid(text) {
  const list = mirrorList(text)
  return list.length <= MAX_MIRRORS && list.every(m => MIRROR_FORM.test(m))
}
