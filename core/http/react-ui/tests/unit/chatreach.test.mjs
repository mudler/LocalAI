import test from 'node:test'
import assert from 'node:assert/strict'
import { levelOf, reasonMark, reasonView, reachKey, LEVEL_GLYPH, LEVEL_TONE } from '../../src/utils/chatReach.js'

// A t that shows the key and its values, so a test reads which words a row uses.
const t = (key, v = {}) => (Object.keys(v).length ? `${key}${JSON.stringify(v)}` : key)

test('chat reach: the level of an answer; anything else is unknown, never local', () => {
  assert.equal(levelOf({ level: 'local' }), 'local')
  assert.equal(levelOf({ level: 'tools' }), 'tools')
  assert.equal(levelOf({ level: 'remote' }), 'remote')
  assert.equal(levelOf(null), 'unknown')
  assert.equal(levelOf({}), 'unknown')
  assert.equal(levelOf({ level: 'green' }), 'unknown')
})

test('chat reach: each level has its own tone; unknown is neutral and shares the question mark with remote', () => {
  assert.deepEqual(new Set([LEVEL_GLYPH.local, LEVEL_GLYPH.tools, LEVEL_GLYPH.remote]).size, 3)
  assert.equal(LEVEL_GLYPH.unknown, LEVEL_GLYPH.remote)
  assert.equal(LEVEL_TONE.local, 'ok')
  assert.equal(LEVEL_TONE.tools, 'warn')
  assert.equal(LEVEL_TONE.remote, 'error')
  assert.equal(LEVEL_TONE.unknown, 'muted')
})

test('chat reach: the mark of a reason', () => {
  assert.equal(reasonMark({ level: 'local' }), 'ok')
  assert.equal(reasonMark({ level: 'tools' }), 'out')
  assert.equal(reasonMark({ level: 'tools', unknown: true }), 'out')
  assert.equal(reasonMark({}), 'warn')
  assert.equal(reasonMark({ level: 'remote' }), 'warn')
})

test('chat reach: a local model names its backend, or says it is chosen when it loads', () => {
  const row = reasonView({ code: 'model_local', level: 'local', subject: 'qwen3-8b', detail: 'llama-cpp', count: 1 }, t)
  assert.equal(row.title, 'privacy.reason.modelLocal')
  assert.equal(row.detail, 'qwen3-8b · llama-cpp')
  assert.equal(row.action, null)
  assert.equal(row.mark, 'ok')
  const chain = reasonView({ code: 'model_local', level: 'local', subject: 'chain', count: 3 }, t)
  assert.equal(chain.detail, 'chain · privacy.reason.autoBackend · privacy.reason.chainLocal{"count":3}')
})

test('chat reach: a proxied model offers another model, and names the upstream when the server gives it', () => {
  const row = reasonView({ code: 'model_proxy', level: 'remote', subject: 'gpt-4o', detail: 'cloud-proxy', upstream: 'api.example.com' }, t)
  assert.equal(row.title, 'privacy.reason.modelProxy')
  assert.equal(row.detail, 'privacy.reason.proxyTo{"model":"gpt-4o","backend":"cloud-proxy","host":"api.example.com"}')
  assert.deepEqual(row.action, { kind: 'model', label: 'privacy.action.changeModel' })
  const via = reasonView({ code: 'model_proxy', level: 'remote', subject: 'peer', detail: 'localai-proxy', via: 'failover' }, t)
  assert.equal(via.title, 'privacy.reason.modelProxyVia')
  assert.equal(via.detail, 'privacy.via{"model":"peer","via":"privacy.viaKind.failover"} · localai-proxy')
})

test('chat reach: tool reasons carry the action that changes them', () => {
  assert.deepEqual(reasonView({ code: 'web', level: 'tools', subject: 'web', detail: 'builtin' }, t).action, { kind: 'builtin', group: 'web', label: 'privacy.action.turnOff' })
  assert.equal(reasonView({ code: 'web', level: 'tools', detail: 'searx' }, t).detail, 'privacy.reason.webAddon{"addon":"searx"}')
  const addon = reasonView({ code: 'addon', level: 'tools', subject: 'ssh', title: 'SSH', count: 1, unknown: true }, t)
  assert.equal(addon.title, 'privacy.reason.addon{"addon":"SSH"}')
  assert.equal(addon.detail, 'privacy.reason.addonConnections{"count":1}')
  assert.deepEqual(addon.action, { kind: 'link', to: '/app/addons/ssh', label: 'privacy.action.manage' })
  assert.equal(addon.mark, 'out')
  assert.deepEqual(reasonView({ code: 'mcp_connector', level: 'tools', subject: 'c1', title: 'Docs' }, t).action, { kind: 'mcp', mcpKey: 'connector:c1', label: 'privacy.action.turnOff' })
  assert.deepEqual(reasonView({ code: 'mcp_server', level: 'tools', subject: 'search' }, t).action, { kind: 'mcp', mcpKey: 'search', label: 'privacy.action.turnOff' })
  assert.equal(reasonView({ code: 'helper_model', level: 'tools', subject: 'v', group: 'media' }, t).action, null)
  assert.equal(reasonView({ code: 'helper_model', level: 'tools', subject: 'v', group: 'media' }, t, { isAdmin: true }).action.to, '/app/settings')
  assert.equal(reasonView({ code: 'shell_network', level: 'tools', detail: 'all' }, t).detail, 'privacy.reason.shellNetworkAll')
  assert.equal(reasonView({ code: 'shell_offline', level: 'local' }, t).mark, 'ok')
})

test('chat reach: a code the page does not know is never shown as fine', () => {
  const row = reasonView({ code: 'teleport', level: 'local', subject: 'x' }, t)
  assert.equal(row.title, 'privacy.reason.other')
  assert.notEqual(row.mark, 'ok')
})

test('chat reach: the key changes with the model, a switch or the network, not with the order of servers', () => {
  const base = { chatId: 'c1', model: 'm', builtins: [{ group: 'web', off: false }], addons: [{ id: 'ssh', off: false }], mcpOff: ['b', 'a'], egress: { effective: 'off', applies: true, rules: [] } }
  const k = reachKey(base)
  assert.equal(reachKey({ ...base, mcpOff: ['a', 'b'] }), k)
  assert.notEqual(reachKey({ ...base, model: 'n' }), k)
  assert.notEqual(reachKey({ ...base, builtins: [{ group: 'web', off: true }] }), k)
  assert.notEqual(reachKey({ ...base, addons: [{ id: 'ssh', off: true }] }), k)
  assert.notEqual(reachKey({ ...base, egress: { effective: 'all', applies: true, rules: [] } }), k)
  assert.equal(typeof reachKey(), 'string')
})
