// SPDX-License-Identifier: MIT
//
// The AI calls of a page, on the host side. A page declares what it may use as
// "grants" in page.json; the frame is credential-free and offline, so the host
// makes each call for it. The checks every kind shares (declaration, consent,
// page version, abort, error codes) are here once; a kind only decides the
// route and how its stream is read. No DOM and no React.

export const AI_ERROR = Object.freeze({
  notDeclared: 'not_declared',
  noAccess: 'no_access',
  notPublished: 'not_published',
  rateLimited: 'rate_limited',
  budgetExceeded: 'budget_exceeded',
  aborted: 'aborted',
  pageChanged: 'page_changed',
  unavailable: 'unavailable',
  invalidRequest: 'invalid_request',
})
const AI_CODES = new Set(Object.values(AI_ERROR))

export const GRANT_KINDS = ['model', 'agent', 'chat']
export const GRANT_MODES = ['viewer', 'author']
// The defaults and bounds of the server, which is the source of truth
// (core/services/studio/pages/grants.go). The host reads page.json the way the
// server does, so it never shows or calls a grant that the server leaves out.
export const DEFAULT_LIMITS = Object.freeze({ rate_per_minute: 20, daily_tokens: 50000 })
const MAX_GRANTS = 16
export const MAX_RATE_PER_MINUTE = 600
export const MAX_DAILY_TOKENS = 10_000_000
const MAX_ID_BYTES = 200
const GRANT_FIELDS = new Set(['kind', 'id', 'mode', 'limits'])
const LIMIT_FIELDS = new Set(['rate_per_minute', 'daily_tokens'])

const aiError = (code, message) => ({ code, message })
const isObject = (v) => Boolean(v) && typeof v === 'object' && !Array.isArray(v)
const onlyFields = (o, allowed) => Object.keys(o).every((k) => allowed.has(k))
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/
const okId = (id) => new TextEncoder().encode(id).length <= MAX_ID_BYTES && !CONTROL.test(id)

// A limit as the server reads it: absent or 0 takes the default, an integer
// in its bounds is kept, anything else makes the grant invalid (null).
function readLimit(v, max, fallback) {
  if (v === undefined || v === null || v === 0) return fallback
  return Number.isInteger(v) && v > 0 && v <= max ? v : null
}

// One grant of page.json as the server reads it (pages.Grant.Normalize), or
// null when the server leaves it out: a known kind, an id for every kind but
// chat, a known mode (viewer when absent), limits only in author mode, no
// field the server does not know.
function readGrant(g) {
  if (!isObject(g) || !onlyFields(g, GRANT_FIELDS)) return null
  const kind = typeof g.kind === 'string' ? g.kind.trim() : ''
  if (!GRANT_KINDS.includes(kind)) return null
  if (g.id !== undefined && typeof g.id !== 'string') return null
  const id = (g.id || '').trim()
  if (kind === 'chat' ? id !== '' : id === '' || !okId(id)) return null
  if (g.mode !== undefined && typeof g.mode !== 'string') return null
  const mode = (g.mode || '').trim() || 'viewer'
  if (!GRANT_MODES.includes(mode)) return null
  // A chat runs as the viewer only, and a viewer grant uses the viewer's own
  // limits: the server refuses both shapes.
  if (kind === 'chat' && mode === 'author') return null
  if (mode === 'viewer' && g.limits !== undefined && g.limits !== null) return null
  const grant = { kind, ...(id ? { id } : {}), mode }
  if (mode === 'author') {
    const l = g.limits ?? {}
    if (!isObject(l) || !onlyFields(l, LIMIT_FIELDS)) return null
    const rate = readLimit(l.rate_per_minute, MAX_RATE_PER_MINUTE, DEFAULT_LIMITS.rate_per_minute)
    const daily = readLimit(l.daily_tokens, MAX_DAILY_TOKENS, DEFAULT_LIMITS.daily_tokens)
    if (rate === null || daily === null) return null
    grant.limits = { rate_per_minute: rate, daily_tokens: daily }
  }
  return grant
}

// The grants of page.json as the host trusts them: the ones the server reads
// (readGrant), the first of each kind and id, at most MAX_GRANTS. Anything
// else is dropped, so a malformed entry grants nothing.
export function normalizeGrants(list) {
  if (!Array.isArray(list)) return []
  const out = []
  for (const g of list) {
    if (out.length >= MAX_GRANTS) break
    const grant = readGrant(g)
    if (grant && !out.some((o) => o.kind === grant.kind && (o.id || '') === (grant.id || ''))) out.push(grant)
  }
  return out
}

export const grantKey = (g) => `${g.kind}:${g.id || ''}`

export function matchGrant(grants, kind, id) {
  return grants.find((g) => g.kind === kind && (g.id || '') === (kind === 'chat' ? '' : String(id || ''))) || null
}

// The consent card states each grant the same way: whose account it runs on,
// and for author mode the limits the author set.
export function limitsText(limits, t) {
  if (!limits) return ''
  return t('ai.limits', { rate: limits.rate_per_minute, tokens: limits.daily_tokens.toLocaleString('en-US') })
}

// Reads a text/event-stream body as the JSON of each "data:" line. "[DONE]"
// ends it; a line that is not JSON is skipped, as a comment line is.
export async function* readSSE(body, signal) {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  const onAbort = () => { reader.cancel().catch(() => {}) }
  signal?.addEventListener('abort', onAbort, { once: true })
  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      let at
      while ((at = buffer.search(/\r?\n\r?\n/)) >= 0) {
        const block = buffer.slice(0, at)
        buffer = buffer.slice(at).replace(/^\r?\n\r?\n/, '')
        const data = block.split(/\r?\n/).filter((l) => l.startsWith('data:')).map((l) => l.slice(5).replace(/^ /, '')).join('\n')
        if (data === '') continue
        if (data.trim() === '[DONE]') return
        try { yield JSON.parse(data) } catch { /* a line that is not JSON */ }
      }
    }
  } finally {
    signal?.removeEventListener('abort', onAbort)
    reader.releaseLock?.()
  }
}

// What a refused call looked like on the wire, as a stable code.
export async function errorFromResponse(res) {
  let body = null
  try { body = await res.json() } catch { /* not JSON */ }
  const code = body?.error?.code
  if (AI_CODES.has(code)) return aiError(code, String(body.error.message || code))
  const message = String(body?.error?.message || (typeof body?.error === 'string' ? body.error : '') || `HTTP ${res.status}`)
  // A refusal without a code of the page SDK (a proxy, an older server) maps
  // by its status the way the server's own codes do.
  if (res.status === 401 || res.status === 403 || res.status === 404) return aiError(AI_ERROR.noAccess, message)
  if (res.status === 400) return aiError(AI_ERROR.invalidRequest, message)
  if (res.status === 409) return aiError(AI_ERROR.pageChanged, message)
  if (res.status === 429) return aiError(AI_ERROR.rateLimited, message)
  return aiError(AI_ERROR.unavailable, message)
}

// Puts the chunks of a model stream back into one chat completion. A model
// call has no tools (agents and chats do), so only the text is kept.
export function foldCompletion(chunks) {
  const out = { id: '', model: '', content: '', finish: null, usage: null }
  for (const c of chunks) {
    out.id = out.id || c.id || ''
    out.model = out.model || c.model || ''
    if (c.usage) out.usage = c.usage
    const ch = c.choices?.[0]
    if (!ch) continue
    if (ch.finish_reason) out.finish = ch.finish_reason
    if (typeof ch.delta?.content === 'string') out.content += ch.delta.content
  }
  return {
    id: out.id, object: 'chat.completion', model: out.model,
    choices: [{ index: 0, message: { role: 'assistant', content: out.content }, finish_reason: out.finish || 'stop' }],
    ...(out.usage ? { usage: out.usage } : {}),
  }
}

// Agent and chat streams: {type:'text', text}, {type:'tool', name}, then
// {type:'done'}. The final result is the whole text and the tools used.
export function foldAgent(chunks) {
  let text = ''
  const tools = []
  for (const c of chunks) {
    if (c.type === 'text' && typeof c.text === 'string') text += c.text
    else if (c.type === 'tool' && typeof c.name === 'string') tools.push(c.name)
  }
  return { text, tools }
}

// createAiHost makes the handler of the bridge method ai.call.
//
//   grants       the page's declared grants (normalizeGrants)
//   allowed      the person allowed AI for this version of the page
//   consentHash  the page version the person allowed
//   currentHash  () => the version of the page now; a change since the consent
//                stops every call with page_changed (a call after a change of
//                code needs a new consent)
//   confirm      (text) => Promise<boolean>: a message of the chat kind is sent
//                only after the person saw it and pressed Send, as for
//                chat.send. Without it the chat kind is unavailable
//   transport    { page({kind, id, request}, signal) } resolves to a fetch
//                Response. Every call, in every mode, goes to the page route:
//                the server keeps only what a page may set and runs the call as
//                the viewer or the author, with that account's rights
//
// call(params, {signal, onChunk}) resolves to the final result and calls
// onChunk with each payload when params.stream is true.
export function createAiHost({ grants, allowed, consentHash = '', currentHash = () => '', confirm, transport }) {
  const declared = normalizeGrants(grants)
  return {
    declared,
    available: (kind, id) => allowed && declared.length > 0 && (kind === undefined || matchGrant(declared, kind, id) !== null),
    async call(params, { signal, onChunk } = {}) {
      const { kind, id, request } = params
      if (!GRANT_KINDS.includes(kind)) throw aiError(AI_ERROR.invalidRequest, 'invalid params: kind')
      if (kind !== 'chat' && (typeof id !== 'string' || id === '' || !okId(id))) throw aiError(AI_ERROR.invalidRequest, 'invalid params: id')
      if (!isObject(request)) throw aiError(AI_ERROR.invalidRequest, 'invalid params: request')
      const grant = matchGrant(declared, kind, id)
      if (!grant) throw aiError(AI_ERROR.notDeclared, 'this page did not declare access to that in page.json')
      if (!allowed) throw aiError(AI_ERROR.noAccess, 'the person did not allow this page to use AI')
      const now = currentHash()
      if (consentHash && now && now !== consentHash) throw aiError(AI_ERROR.pageChanged, 'the page changed since it was allowed; it must be allowed again')
      if (signal?.aborted) throw aiError(AI_ERROR.aborted, 'the call was aborted')
      if (kind === 'chat') {
        if (typeof request.message !== 'string' || request.message.trim() === '') throw aiError(AI_ERROR.invalidRequest, 'request.message is required')
        if (!confirm) throw aiError(AI_ERROR.unavailable, 'the chat of this page cannot be used here')
        if (!(await confirm(request.message))) throw aiError(AI_ERROR.aborted, 'the person did not send the message')
        if (signal?.aborted) throw aiError(AI_ERROR.aborted, 'the call was aborted')
      }

      let res
      try {
        res = await transport.page({ kind, ...(id ? { id } : {}), request }, signal)
      } catch (e) {
        if (signal?.aborted || e?.name === 'AbortError') throw aiError(AI_ERROR.aborted, 'the call was aborted')
        throw aiError(AI_ERROR.unavailable, String(e?.message || 'the call failed'))
      }
      if (!res.ok) throw await errorFromResponse(res)

      const chunks = []
      try {
        for await (const payload of readSSE(res.body, signal)) {
          if (payload?.error) {
            const code = AI_CODES.has(payload.error.code) ? payload.error.code : AI_ERROR.unavailable
            throw aiError(code, String(payload.error.message || code))
          }
          if (payload?.type === 'done') continue
          chunks.push(payload)
          if (params.stream && onChunk) onChunk(payload)
        }
      } catch (e) {
        if (e?.code) throw e
        if (signal?.aborted || e?.name === 'AbortError') throw aiError(AI_ERROR.aborted, 'the call was aborted')
        throw aiError(AI_ERROR.unavailable, String(e?.message || 'the stream broke'))
      }
      if (signal?.aborted) throw aiError(AI_ERROR.aborted, 'the call was aborted')
      return kind === 'model' ? foldCompletion(chunks) : foldAgent(chunks)
    },
  }
}
