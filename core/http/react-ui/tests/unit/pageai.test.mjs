// SPDX-License-Identifier: MIT
import test from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { AI_ERROR, createAiHost, foldAgent, foldCompletion, normalizeGrants, readSSE } from '../../src/utils/pageAi.js'
import { allowAi, consentState, forgetAi } from '../../src/utils/pageAiConsent.js'
import { grantProblem, grantRows, metaWithGrants, newGrant, saveGrants } from '../../src/utils/pageGrants.js'
import { buildPageSrcdoc, createPageHost } from '../../src/utils/pagesBridge.js'

const sse = (...payloads) => new Response(payloads.map((p) => `data: ${typeof p === 'string' ? p : JSON.stringify(p)}\n\n`).join(''), { status: 200, headers: { 'content-type': 'text/event-stream' } })
const chunk = (content, extra = {}) => ({ id: 'c1', model: 'm', choices: [{ index: 0, delta: { content }, ...extra }] })
const json = (status, body) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })

test('grants: read as the server reads them; author limits get defaults', () => {
  const out = normalizeGrants([
    { kind: 'model', id: 'qwen' },
    { kind: 'agent', id: 'helper', mode: 'author', limits: { rate_per_minute: 5, daily_tokens: 1000 } },
    { kind: 'agent', id: 'x2', mode: 'author' },
    { kind: 'chat' },
    { kind: 'chat', id: 'nope' },
    { kind: 'model' },
    { kind: 'tool', id: 'x' },
    { kind: 'model', id: 'y', mode: 'root' },
    { kind: 'model', id: 'qwen' },
    null,
    { kind: 'model', id: 'v', mode: 'viewer', limits: { rate_per_minute: 1 } },
    { kind: 'model', id: 'extra', note: 'unknown field' },
    { kind: 'agent', id: 'big', mode: 'author', limits: { rate_per_minute: 601 } },
    { kind: 'agent', id: 'frac', mode: 'author', limits: { daily_tokens: 1.5 } },
    { kind: 'agent', id: 'odd', mode: 'author', limits: { burst: 1 } },
    { kind: ' model ', id: ' spaced ', mode: ' viewer ' },
    { kind: 'agent', id: 'zero', mode: 'author', limits: { rate_per_minute: 0, daily_tokens: 7 } },
    { kind: 'model', id: 'x'.repeat(201) },
    { kind: 'model', id: 'bad\u0007id' },
  ])
  assert.deepEqual(out.map((g) => `${g.kind}:${g.id || ''}:${g.mode}`), ['model:qwen:viewer', 'agent:helper:author', 'agent:x2:author', 'chat::viewer', 'model:spaced:viewer', 'agent:zero:author'],
    'a viewer grant with limits, an unknown field and a limit out of bounds are left out, as the server does')
  assert.deepEqual(out[5].limits, { rate_per_minute: 20, daily_tokens: 7 }, 'a zero limit takes the default')
  assert.deepEqual(out[1].limits, { rate_per_minute: 5, daily_tokens: 1000 })
  assert.deepEqual(out[2].limits, { rate_per_minute: 20, daily_tokens: 50000 })
  assert.equal(out[0].limits, undefined, 'limits only matter in author mode')
  assert.deepEqual(normalizeGrants(undefined), [])
})

test('readSSE: reads data lines across chunk borders and stops at [DONE]', async () => {
  const enc = new TextEncoder()
  const body = new ReadableStream({
    start(c) {
      c.enqueue(enc.encode('data: {"a":1}\n\ndata: {"a'))
      c.enqueue(enc.encode('":2}\n\n: comment\n\ndata: not json\n\ndata: [DONE]\n\ndata: {"a":3}\n\n'))
      c.close()
    },
  })
  const seen = []
  for await (const p of readSSE(body)) seen.push(p.a)
  assert.deepEqual(seen, [1, 2])
})

test('fold: a model stream becomes one completion of text only, an agent stream becomes text and tools', () => {
  const done = foldCompletion([chunk('Hel'), chunk('lo'), { choices: [{ delta: { tool_calls: [{ index: 0, id: 't', function: { name: 'f', arguments: '{}' } }] } }] },
    { choices: [{ delta: {}, finish_reason: 'stop' }], usage: { total_tokens: 7 } }])
  assert.deepEqual(done.choices[0].message, { role: 'assistant', content: 'Hello' }, 'a model call has no tools: no tool call is folded')
  assert.equal(done.choices[0].finish_reason, 'stop')
  assert.equal(done.usage.total_tokens, 7)
  assert.deepEqual(foldAgent([{ type: 'text', text: 'a' }, { type: 'tool', name: 'search' }, { type: 'text', text: 'b' }, { type: 'done' }]), { text: 'ab', tools: ['search'] })
})

function aiHost(over = {}) {
  const calls = []
  const transport = {
    page: async (body) => {
      calls.push(['page', body])
      return body.kind === 'model' ? sse(chunk('hi'), '[DONE]') : sse({ type: 'text', text: 'ok' }, { type: 'tool', name: 'web' }, { type: 'done' }, '[DONE]')
    },
    ...over.transport,
  }
  const host = createAiHost({
    grants: over.grants || [{ kind: 'model', id: 'qwen' }, { kind: 'model', id: 'pub', mode: 'author' }, { kind: 'agent', id: 'helper', mode: 'author' }, { kind: 'chat' }],
    allowed: over.allowed ?? true, consentHash: over.consentHash ?? 'h1', currentHash: over.currentHash || (() => 'h1'), transport,
    confirm: 'confirm' in over ? over.confirm : async (text) => { calls.push(['confirm', text]); return true },
  })
  return { host, calls }
}
const req = { messages: [{ role: 'user', content: 'x' }] }
const code = (p) => p.then(() => 'no error', (e) => e.code)

test('ai host: refuses what the page did not declare, with every kind', async () => {
  const { host, calls } = aiHost()
  assert.equal(await code(host.call({ kind: 'model', id: 'other', request: req })), AI_ERROR.notDeclared)
  assert.equal(await code(host.call({ kind: 'agent', id: 'qwen', request: req })), AI_ERROR.notDeclared, 'the kind is part of the declaration')
  assert.equal(await code(createAiHost({ grants: [], allowed: true, transport: {} }).call({ kind: 'chat', request: req })), AI_ERROR.notDeclared)
  assert.equal(await code(host.call({ kind: 'bogus', id: 'x', request: req })), AI_ERROR.invalidRequest)
  assert.equal(await code(host.call({ kind: 'model', id: 'qwen', request: 'text' })), 'invalid_request', 'one code for a bad call, the one the server uses')
  assert.deepEqual(calls, [])
})

test('ai host: without consent every call is no_access, and a changed page is page_changed', async () => {
  assert.equal(await code(aiHost({ allowed: false }).host.call({ kind: 'model', id: 'qwen', request: req })), AI_ERROR.noAccess)
  assert.equal(await code(aiHost({ currentHash: () => 'h2' }).host.call({ kind: 'model', id: 'qwen', request: req })), AI_ERROR.pageChanged)
  assert.equal(aiHost({ allowed: false }).host.available(), false)
  assert.equal(aiHost().host.available('model', 'qwen'), true)
  assert.equal(aiHost().host.available('model', 'nope'), false)
})

test('ai host: every call goes to the page route, a viewer-mode model too', async () => {
  const { host, calls } = aiHost()
  const done = await host.call({ kind: 'model', id: 'qwen', request: { ...req, model: 'spoofed' } })
  assert.deepEqual(calls[0], ['page', { kind: 'model', id: 'qwen', request: { ...req, model: 'spoofed' } }], 'the server picks the model of the grant')
  assert.equal(done.choices[0].message.content, 'hi')
  await host.call({ kind: 'model', id: 'pub', request: req })
  assert.deepEqual([calls[1][0], calls[1][1].kind, calls[1][1].id], ['page', 'model', 'pub'])
  const agent = await host.call({ kind: 'agent', id: 'helper', request: { message: 'go' } })
  assert.equal(calls[2][0], 'page')
  assert.deepEqual(agent, { text: 'ok', tools: ['web'] })
  assert.equal(calls.some((c) => c[0] === 'confirm'), false, 'an agent call needs no Send')
})

test('ai host: a chat message is sent only after the person pressed Send', async () => {
  const { host, calls } = aiHost()
  await host.call({ kind: 'chat', request: { message: 'plan my day' } })
  assert.deepEqual(calls.map((c) => c[0]), ['confirm', 'page'])
  assert.equal(calls[0][1], 'plan my day')
  assert.equal(calls[1][1].id, undefined)
  const declined = aiHost({ confirm: async () => false })
  assert.equal(await code(declined.host.call({ kind: 'chat', request: { message: 'x' } })), AI_ERROR.aborted)
  assert.deepEqual(declined.calls, [], 'a dismissed message is not sent')
  const none = aiHost({ confirm: undefined })
  assert.equal(await code(none.host.call({ kind: 'chat', request: { message: 'x' } })), AI_ERROR.unavailable)
  assert.equal(await code(host.call({ kind: 'chat', request: { message: ' ' } })), AI_ERROR.invalidRequest)
})

test('ai host: streams chunks only when asked, and maps errors to the stable codes', async () => {
  const { host } = aiHost()
  const got = []
  await host.call({ kind: 'agent', id: 'helper', request: {}, stream: true }, { onChunk: (c) => got.push(c.type) })
  assert.deepEqual(got, ['text', 'tool'])
  const quiet = []
  await host.call({ kind: 'agent', id: 'helper', request: {}, stream: false }, { onChunk: (c) => quiet.push(c) })
  assert.deepEqual(quiet, [])
  const refuse = (status, body) => aiHost({ transport: { page: async () => json(status, body) } }).host.call({ kind: 'agent', id: 'helper', request: {} })
  assert.equal(await code(refuse(429, { error: { code: 'rate_limited', message: 'slow' } })), 'rate_limited')
  assert.equal(await code(refuse(402, { error: { code: 'budget_exceeded', message: 'x' } })), 'budget_exceeded')
  assert.equal(await code(refuse(404, { error: { code: 'not_published', message: 'x' } })), 'not_published')
  assert.equal(await code(refuse(401, { error: 'sign in' })), 'no_access', 'an unknown refusal maps by status')
  assert.equal(await code(refuse(404, 'gone')), 'no_access', 'a bare 404 is a page the caller cannot reach')
  assert.equal(await code(refuse(409, {})), 'page_changed')
  assert.equal(await code(refuse(400, {})), 'invalid_request')
  assert.equal(await code(refuse(500, 'boom')), 'unavailable')
  const mid = aiHost({ transport: { page: async () => sse({ type: 'text', text: 'a' }, { error: { code: 'budget_exceeded', message: 'spent' } }) } })
  assert.equal(await code(mid.host.call({ kind: 'agent', id: 'helper', request: {} })), 'budget_exceeded')
  const down = aiHost({ transport: { page: async () => { throw new TypeError('network') } } })
  assert.equal(await code(down.host.call({ kind: 'agent', id: 'helper', request: {} })), 'unavailable')
})

test('ai host: an abort ends the call as aborted', async () => {
  const ctl = new AbortController()
  const slow = aiHost({ transport: { page: async (_b, signal) => new Response(new ReadableStream({ start(c) { signal.addEventListener('abort', () => c.error(Object.assign(new Error('x'), { name: 'AbortError' }))) } }), { status: 200 }) } })
  const p = slow.host.call({ kind: 'agent', id: 'helper', request: {} }, { signal: ctl.signal })
  setTimeout(() => ctl.abort(), 5)
  assert.equal(await code(p), 'aborted')
  assert.equal(await code(aiHost().host.call({ kind: 'agent', id: 'helper', request: {} }, { signal: AbortSignal.abort() })), 'aborted')
})

test('page host: ai.call answers chunks then the result, abort stops it, and no handler is unavailable', async () => {
  const sent = []
  let release
  const ai = {
    call: async (params, { signal, onChunk }) => {
      onChunk({ n: 1 }); onChunk({ n: 2 })
      if (params.id === 'slow') await new Promise((_r, rej) => { release = rej; signal.addEventListener('abort', () => rej({ code: 'aborted', message: 'stopped' })) })
      return { done: true, kind: params.kind }
    },
  }
  const h = createPageHost({ post: (m) => sent.push(m), files: {}, chat: {}, ai })
  await h.receive({ id: 1, method: 'ai.call', params: { kind: 'model', id: 'm', request: {}, stream: true } })
  assert.deepEqual(sent, [{ id: 1, chunk: { n: 1 } }, { id: 1, chunk: { n: 2 } }, { id: 1, result: { done: true, kind: 'model' } }])
  sent.length = 0
  const running = h.receive({ id: 2, method: 'ai.call', params: { kind: 'agent', id: 'slow', request: {} } })
  await new Promise((r) => setTimeout(r, 5))
  await h.receive({ abort: 2 })
  await running
  assert.equal(sent.at(-1).error.code, 'aborted')
  assert.ok(release)
  const none = []
  await createPageHost({ post: (m) => none.push(m), files: {}, chat: {} }).receive({ id: 1, method: 'ai.call', params: {} })
  assert.equal(none[0].error.code, 'unavailable')
})

// Objects made inside the sandbox have another prototype: compare their JSON.
const plain = (v) => JSON.parse(JSON.stringify(v))

// The bridge inside the frame, run in a sandbox, talking to a fake host.
function frame(ai) {
  const posted = []
  let onMessage
  const sandbox = {
    console: { warn() {}, error() {}, log() {} }, setTimeout, Promise, Response, Request, Blob, TextEncoder, DOMException, JSON, Object, String, Error, TypeError, URL, Symbol, AbortController,
    document: { baseURI: 'http://localai.test/app/pages/x', readyState: 'complete', documentElement: { setAttribute() {}, style: {} }, addEventListener() {} },
    scrollTo() {}, addEventListener: (t, fn) => { if (t === 'message') onMessage = fn },
  }
  sandbox.window = sandbox
  sandbox.parent = {}
  vm.createContext(sandbox)
  vm.runInContext(/<script>([\s\S]*?)<\/script>/.exec(buildPageSrcdoc('', { name: 'x', ai }))[1], sandbox)
  let deliver
  const port = { postMessage: (m) => posted.push(plain(m)) }
  Object.defineProperty(port, 'onmessage', { set: (f) => { deliver = f } })
  onMessage({ source: sandbox.parent, data: { type: 'localai:init' }, ports: [port] })
  return { api: sandbox.localai, posted, reply: (m) => deliver({ data: m }), sandbox }
}

test('frame SDK: localai.call sends ai.call, resolves with the result and rejects with the code', async () => {
  const f = frame({ allowed: true, grants: [{ kind: 'model', id: 'qwen' }] })
  const p = f.api.call('model', 'qwen', { messages: [] })
  assert.deepEqual(f.posted[0], { id: 1, method: 'ai.call', params: { kind: 'model', id: 'qwen', request: { messages: [] }, stream: false } })
  f.reply({ id: 1, result: { ok: 1 } })
  assert.deepEqual(await p, { ok: 1 })
  const q = f.api.chat.completions({ model: 'qwen', messages: [] })
  assert.equal(f.posted[1].params.id, 'qwen')
  f.reply({ id: 2, error: { code: 'no_access', message: 'not allowed' } })
  await assert.rejects(q, (e) => e.code === 'no_access' && /not allowed/.test(e.message))
})

test('frame SDK: a stream is an async iterable of chunks with the whole answer in result', async () => {
  const f = frame({ allowed: true, grants: [{ kind: 'model', id: 'qwen' }] })
  const s = f.api.call('model', 'qwen', {}, { stream: true })
  assert.equal(f.posted[0].params.stream, true)
  f.reply({ id: 1, chunk: { n: 1 } })
  const it = s[Symbol.asyncIterator]()
  assert.deepEqual(plain(await it.next()), { value: { n: 1 }, done: false })
  const waiting = it.next()
  f.reply({ id: 1, chunk: { n: 2 } })
  assert.deepEqual(plain(await waiting), { value: { n: 2 }, done: false })
  f.reply({ id: 1, result: { all: true } })
  assert.equal((await it.next()).done, true)
  assert.deepEqual(await s.result, { all: true })
  const failing = f.api.call('model', 'qwen', {}, { stream: true })
  const next = failing[Symbol.asyncIterator]().next()
  f.reply({ id: 2, error: { code: 'budget_exceeded', message: 'spent' } })
  await assert.rejects(next, (e) => e.code === 'budget_exceeded')
  await assert.rejects(failing.result, (e) => e.code === 'budget_exceeded')
})

test('frame SDK: an abort signal tells the host and rejects the call at once', async () => {
  const f = frame({ allowed: true, grants: [] })
  const ctl = new AbortController()
  const p = f.api.call('agent', 'a', {}, { signal: ctl.signal })
  ctl.abort()
  await assert.rejects(p, (e) => e.code === 'aborted')
  assert.deepEqual(f.posted.at(-1), { abort: 1 })
  f.reply({ id: 1, error: { code: 'aborted', message: 'late' } })
  const early = f.api.call('agent', 'a', {}, { signal: AbortSignal.abort() })
  await assert.rejects(early, (e) => e.code === 'aborted')
})

test('frame SDK: agents.send streams to the listeners of agents.on, and ai.available follows the declaration and the consent', async () => {
  const f = frame({ allowed: true, grants: [{ kind: 'agent', id: 'helper' }, { kind: 'chat' }] })
  const seen = []
  const off = f.api.agents.on('helper', 'text', (t) => seen.push(`text:${t}`))
  f.api.agents.on('helper', 'tool', (t) => seen.push(`tool:${t}`))
  f.api.agents.on('helper', 'done', (r) => seen.push(`done:${r.text}`))
  const p = f.api.agents.send('helper', 'hello')
  assert.deepEqual(f.posted[0].params, { kind: 'agent', id: 'helper', request: { message: 'hello' }, stream: true })
  f.reply({ id: 1, chunk: { type: 'text', text: 'a' } })
  f.reply({ id: 1, chunk: { type: 'tool', name: 'web' } })
  f.reply({ id: 1, result: { text: 'a', tools: ['web'] } })
  assert.deepEqual(await p, { text: 'a', tools: ['web'] })
  assert.deepEqual(seen, ['text:a', 'tool:web', 'done:a'])
  off()
  assert.throws(() => f.api.agents.on('helper', 'bogus', () => {}), /unknown event/)
  assert.equal(f.api.ai.available(), true)
  assert.equal(f.api.ai.available('agent', 'helper'), true)
  assert.equal(f.api.ai.available('agent', 'other'), false)
  assert.equal(f.api.ai.available('chat'), true)
  assert.equal(frame({ allowed: false, grants: [{ kind: 'chat' }] }).api.ai.available(), false, 'declared but not allowed')
  assert.equal(frame(undefined).api.ai.available(), false, 'no grants, no AI')
})

test('settings: rows join declared and published grants, a stale published grant stays revocable', () => {
  const rows = grantRows(
    [{ kind: 'model', id: 'a' }, { kind: 'agent', id: 'b', mode: 'author', limits: { rate_per_minute: 3, daily_tokens: 9 } }, { kind: 'agent', id: 'c', mode: 'author' }],
    [{ kind: 'agent', id: 'b', limits: { rate_per_minute: 3, daily_tokens: 9 } }, { kind: 'agent', id: 'gone', limits: { rate_per_minute: 1, daily_tokens: 1 } }],
  )
  assert.deepEqual(rows.map((r) => [r.key, Boolean(r.published), r.orphan]), [['model:a', false, false], ['agent:b', true, false], ['agent:c', false, false], ['agent:gone', true, true]])
})

test('settings: a grant published for an earlier version is unpublished, so the owner can publish it again', () => {
  const rows = grantRows(
    [{ kind: 'agent', id: 'b', mode: 'author' }, { kind: 'model', id: 'v' }],
    [{ kind: 'agent', id: 'b', limits: { rate_per_minute: 3, daily_tokens: 9 }, stale: true }, { kind: 'model', id: 'v', stale: true }],
  )
  assert.deepEqual(rows.map((r) => [r.key, r.published, r.stale]), [['agent:b', null, true], ['model:v', null, false]])
  assert.equal(grantRows([], [{ kind: 'agent', id: 'old', stale: true }])[0].published.id, 'old', 'an orphan stays revocable')
})

test('settings: a new grant is checked, and page.json keeps every other field', () => {
  const g = (o) => newGrant({ kind: 'agent', id: ' helper ', mode: 'author', ...o })
  assert.deepEqual(g({}).limits, { rate_per_minute: 20, daily_tokens: 50000 })
  assert.equal(g({}).id, 'helper')
  assert.equal(grantProblem(g({}), []), '')
  assert.equal(grantProblem(g({}), [g({})]), 'duplicate')
  assert.equal(grantProblem(newGrant({ kind: 'model', id: '', mode: 'viewer' }), []), 'id')
  assert.equal(grantProblem(g({ rate: 0 }), []), 'rate')
  assert.equal(grantProblem(g({ tokens: 1.5 }), []), 'tokens')
  assert.equal(grantProblem(newGrant({ kind: 'chat', mode: 'viewer' }), []), '')
  assert.equal(grantProblem(newGrant({ kind: 'chat', mode: 'author' }), []), 'chatAuthor', 'a chat runs as the viewer only')
  assert.equal(grantProblem(g({ rate: 601 }), []), 'rate', 'the server caps the rate at 600')
  assert.equal(grantProblem(g({ tokens: 10_000_001 }), []), 'tokens')
  const text = metaWithGrants('{"title":"T","widget":{"size":"small"}}', [g({})])
  assert.deepEqual(JSON.parse(text), { title: 'T', widget: { size: 'small' }, grants: [g({})] })
  assert.deepEqual(JSON.parse(metaWithGrants(text, [])), { title: 'T', widget: { size: 'small' } }, 'no grants removes the field')
  assert.deepEqual(JSON.parse(metaWithGrants('', [])), {})
  assert.throws(() => metaWithGrants('[1]', []), /not an object/)
})

test('settings: saving writes page.json against the version read, then publishes the author grants again', async () => {
  const log = []
  const api = {
    read: async () => ({ content: '{"title":"T"}', version: 4 }),
    writeMeta: async (name, content, base) => { log.push(['write', name, 'page.json', base, JSON.parse(content).grants?.length ?? 0]) },
    grants: async (name) => { log.push(['grants', name]); return { hash: 'h-after' } },
    publishGrant: async (name, grant) => { log.push(['publish', name, grant.kind, grant.id, grant.hash]) },
  }
  const author = { kind: 'agent', id: 'helper', mode: 'author', limits: { rate_per_minute: 2, daily_tokens: 3 } }
  await saveGrants(api, 'tool', [author], [author])
  assert.deepEqual(log, [['write', 'tool', 'page.json', 4, 1], ['grants', 'tool'], ['publish', 'tool', 'agent', 'helper', 'h-after']],
    'the publish names the version the write made')
  const missing = { ...api, read: async () => { throw Object.assign(new Error('x'), { status: 404 }) } }
  log.length = 0
  await saveGrants(missing, 'tool', [], [])
  assert.deepEqual(log, [['write', 'tool', 'page.json', 0, 0]])
  await assert.rejects(saveGrants({ ...api, read: async () => { throw Object.assign(new Error('boom'), { status: 500 }) } }, 'tool', [], []), /boom/)
})

test('consent: kept per page against its version; a new version is asked again', () => {
  const mem = new Map()
  const storage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => mem.set(k, v) }
  assert.equal(consentState(storage, 'own:a', 'h1'), 'none')
  allowAi(storage, 'own:a', 'h1')
  assert.equal(consentState(storage, 'own:a', 'h1'), 'allowed')
  assert.equal(consentState(storage, 'own:a', 'h2'), 'changed')
  assert.equal(consentState(storage, 'own:b', 'h1'), 'none')
  forgetAi(storage, 'own:a')
  assert.equal(consentState(storage, 'own:a', 'h1'), 'none')
  mem.set('localai.page-ai-consent', '{broken')
  assert.equal(consentState(storage, 'own:a', 'h1'), 'none', 'a broken record asks again')
  assert.equal(consentState(null, 'own:a', 'h1'), 'none')
})

test('srcdoc: the policy does not change and the page learns only the targets of its grants', () => {
  const doc = buildPageSrcdoc('<p>x</p>', { name: 'x', ai: { allowed: true, grants: [{ kind: 'model', id: 'm', mode: 'author', limits: { rate_per_minute: 1 } }] } })
  assert.match(doc, /connect-src 'none'/)
  assert.match(doc, /"ai":\{"allowed":true,"grants":\[\{"kind":"model","id":"m"\}\]\}/)
})
