import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'
import { setTheme } from './home-fixtures.js'

// In a chat of a messaging app, whether the LocalAI tools and the MCP tools run
// depends on who writes, so the Tools menu says it on each of them. The API is
// stubbed.

const panel = {
  builtins: [
    { group: 'localai_client', tools: ['generate_image'], off: false, usable: true, title: 'LocalAI client' },
    { group: 'web', tools: ['web_search'], off: false, usable: true, title: 'Web' },
  ],
  servers: [{ name: 'crm', off: false, usable: true }],
  connectors: [{ id: 'a1', name: 'Tracker', off: false, usable: true }],
  addons: [],
  off: [],
}

async function stubChat(page, origin) {
  const detail = {
    id: 'c1', title: 'Deck', model: 'qwen3-8b', kind: 'chat', created: '2026-10-25T10:00:00Z', updated: '2026-10-25T10:00:00Z',
    running: false, last_turn: 'done', pending: [], ...(origin ? { origin, origin_id: 'x' } : {}),
  }
  await page.route('**/api/chats/c1/events', route => route.abort())
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({
    json: { conversations: [{ ...detail, pending: undefined }], persistent: true, files: true, files_reason: '' },
  }))
  await page.route('**/api/chats/c1/tools', route => route.fulfill({ json: panel }))
}

const row = (page, text) => page.getByTestId('chat-tools-item').filter({ hasText: text })

test.describe('Tools menu of a messaging chat', () => {
  test.beforeEach(async ({ page }) => { await mockChat(page); await setTheme(page, 'light') })

  test('says that the LocalAI and MCP tools depend on who writes', async ({ page }) => {
    await stubChat(page, 'connector')
    await page.goto('/app/chats/c1')
    await page.getByTestId('chat-tools-button').click()
    await expect(page.getByTestId('chat-tools-by-sender')).toContainText('images, video, speech')
    for (const name of [/client/, /crm/, /Tracker/]) {
      await expect(row(page, name)).toContainText('Depends on who writes')
    }
    await expect(row(page, /Look things up/)).not.toContainText('Depends on who writes')
  })

  test('says nothing of the kind in a chat of the web page', async ({ page }) => {
    await stubChat(page)
    await page.goto('/app/chats/c1')
    await page.getByTestId('chat-tools-button').click()
    await expect(row(page, /crm/)).toBeVisible()
    await expect(page.getByTestId('chat-tools-by-sender')).toHaveCount(0)
    await expect(page.getByText('Depends on who writes')).toHaveCount(0)
  })
})
