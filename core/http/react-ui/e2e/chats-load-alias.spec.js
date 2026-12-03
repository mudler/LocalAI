import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The load card of a waiting reply falls back to the staging operations when
// load-status has nothing. The server lists those under the model that serves
// the request, so a chat on an alias must look for the alias target.

const AT = '2026-11-24T10:00:00Z'
const MODELS = [
  { id: 'qwen3-8b', capabilities: ['FLAG_CHAT'] },
  { id: 'fast', capabilities: ['FLAG_CHAT'], alias_of: 'qwen3-8b' },
]

async function openWaiting(page, model) {
  const chat = { id: 'n1', title: 'Cold', model, kind: 'chat', created: AT, updated: AT, pending: [] }
  await page.addInitScript(() => {
    window.EventSource = class {
      constructor() { setTimeout(() => this.onopen && this.onopen(), 0) }
      addEventListener() {}
      close() {}
    }
  })
  await mockChat(page, { models: MODELS, loaded: [], features: { distributed: true } })
  await page.route('**/api/models/*/load-status', route => route.fulfill({ status: 404, json: { error: { message: 'no load', code: 404 } } }))
  await page.route('**/api/operations', route => route.fulfill({
    json: { operations: [{ id: 'staging:qwen3-8b', jobID: 'staging:qwen3-8b', name: 'qwen3-8b', fullName: 'qwen3-8b', taskType: 'staging', progress: 40, nodeName: 'worker-1', message: '' }] },
  }))
  await page.route(/\/api\/chats\/n1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: [{ seq: 1, turn: 1, role: 'user', text: 'hello', at: AT }] } }))
  await page.route('**/api/chats/n1/tools', route => route.fulfill({ json: { addons: [], servers: [], connectors: [], off: [], builtins: [] } }))
  await page.route('**/api/chats/n1/addons', route => route.fulfill({ json: { addons: [] } }))
  await page.route('**/api/chats/n1', route => route.fulfill({ json: { ...chat, running: true } }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...chat, running: true, pending: undefined }], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.goto('/app/chats/n1')
}

test.describe('Staging progress of a waiting reply', () => {
  for (const model of ['qwen3-8b', 'fast']) {
    test(`shows the transfer for a chat on ${model}`, async ({ page }) => {
      await openWaiting(page, model)
      await expect(page.getByTestId('chat-load-phase')).toContainText('worker-1')
      await expect(page.getByTestId('chat-load-pct')).toHaveText('40%')
    })
  }
})
