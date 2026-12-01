// Fixtures of the privacy shield specs: a chat with its API stubbed, the
// level from GET /api/chats/{id}/reach and the usage from a faked event
// stream. All names are made up.
import { expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

const AT = '2026-10-25T10:00:00Z'
const HISTORY = [
  { seq: 1, turn: 1, role: 'user', text: 'Compare the quotes.', at: AT },
  { seq: 2, turn: 1, role: 'assistant', text: 'The second one is cheapest.', at: AT },
]

export const REACH = {
  local: {
    level: 'local',
    reasons: [
      { code: 'model_local', level: 'local', subject: 'qwen3-8b', detail: 'llama-cpp', count: 1, change: 'model' },
      { code: 'no_tools', level: 'local', change: 'tools' },
    ],
  },
  tools: {
    level: 'tools',
    reasons: [
      { code: 'addon', level: 'tools', subject: 'ssh', title: 'SSH', count: 1, unknown: true, change: 'addon' },
      { code: 'web', level: 'tools', subject: 'web', detail: 'builtin', change: 'tools' },
      { code: 'model_local', level: 'local', subject: 'qwen3-8b', detail: 'llama-cpp', count: 1, change: 'model' },
    ],
  },
  remote: {
    level: 'remote',
    reasons: [
      { code: 'model_proxy', level: 'remote', subject: 'qwen3-8b', detail: 'cloud-proxy', upstream: 'api.example.com', change: 'model' },
      { code: 'web', level: 'tools', subject: 'web', detail: 'builtin', change: 'tools' },
    ],
  },
}

// A long model and node name: the boxes must cut them, not scroll sideways.
export const LONG_USAGE = {
  used: 69714, limit: 131072, completion: 812, tokens_per_second: 38.2, prompt_ms: 1840,
  model: 'qwen3-coder-30b-a3b-instruct-q4_k_m-with-a-very-long-variant-name',
  node: '3f2a9c1e-0b7d-4e55-9a10-6c2d8e4f7b31', node_name: 'worker-node-with-a-rather-long-name-01',
}

export async function openChat(page, { level = 'local', reach = REACH[level], theme = '' } = {}) {
  await page.addInitScript((t) => {
    if (t) { try { localStorage.setItem('localai-theme', t) } catch { /* private window */ } }
    window.__sources = []
    window.EventSource = class {
      constructor(url) { this.url = url; this.l = {}; window.__sources.push(this); setTimeout(() => this.onopen && this.onopen(), 0) }
      addEventListener(kind, fn) { (this.l[kind] = this.l[kind] || []).push(fn) }
      close() { this.closed = true }
    }
    window.__emit = (kind, payload) => {
      const src = window.__sources.filter((x) => x.url.includes('/api/chats/c1/events') && !x.closed).pop()
      for (const fn of (src && src.l[kind]) || []) fn({ data: JSON.stringify(payload) })
    }
  }, theme)
  await mockChat(page)
  const detail = { id: 'c1', title: 'Quotes', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: 'done', pending: [] }
  const calls = { reach: 0 }
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: HISTORY } }))
  await page.route('**/api/chats/c1/reach', (route) => {
    calls.reach++
    return reach ? route.fulfill({ json: reach }) : route.fulfill({ status: 500, json: { error: { message: 'boom' } } })
  })
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [detail], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.goto('/app/chats/c1')
  await expect(page.getByTestId('chat-foot')).toBeVisible()
  return calls
}

export const emitUsage = (page, usage = LONG_USAGE) => page.evaluate((u) => window.__emit('usage', { kind: 'usage', usage: u }), usage)
