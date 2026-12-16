import { test, expect } from './coverage-fixtures.js'
import { mockDiscovery, newState } from './discovery-fixtures.js'

// An answer whose turn touched many files draws a few chips and a "+N more"
// control. The full list and the Files pane draw a page at a time, so the chat
// stays responsive. API calls are stubbed.

const AT = '2026-10-30T09:00:00Z'
const CHAT = { id: 'c1', title: 'Many files', model: 'qwen3-8b-instruct', kind: 'chat', created: AT, updated: AT, running: false }

const filesOf = (n) => Array.from({ length: n }, (_, i) => {
  const name = `module-${String(i).padStart(4, '0')}.csv`
  return { name, path: `/Chats/x/${name}`, guest_path: `/workspace/home/Chats/x/${name}`, size: 2048, mime: '', origin: 'model', turn: 1, at: AT }
})

async function open(page, files) {
  await mockDiscovery(page, newState({ chats: [CHAT] }))
  await page.route(/\/api\/chats(\?.*)?$/, r => r.fulfill({ json: { conversations: [CHAT], persistent: true, files: true } }))
  await page.route('**/api/chats/c1', r => r.fulfill({ json: { ...CHAT, pending: [] } }))
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, r => r.fulfill({ json: { messages: [{ seq: 1, turn: 1, role: 'user', text: 'Make the files', at: AT }, { seq: 2, turn: 1, role: 'assistant', text: 'Done.', at: AT }] } }))
  await page.route(/\/api\/chats\/c1\/files(\?.*)?$/, r => r.fulfill({ json: { files, folder: '/workspace/home/Chats/x/', folder_path: '/Chats/x' } }))
  await page.route(/\/api\/chats\/files\/(content|preview)\?/, r => r.fulfill({ status: 200, contentType: 'text/plain', body: 'a,b\n1,2\n' }))
  await page.route('**/api/chats/c1/events', () => {})
  await page.goto('/app/chats/c1')
  await expect(page.getByTestId('chat-file-chip').first()).toBeVisible({ timeout: 15_000 })
}

const row = (page) => page.getByTestId('chat-file-chips')

test('a few files show one chip each and no control', async ({ page }) => {
  await open(page, filesOf(7))
  await expect(row(page).getByTestId('chat-file-chip')).toHaveCount(7)
  await expect(page.getByTestId('chat-files-more')).toHaveCount(0)
})

test('many files fold behind "+N more", and the full list scrolls, grows and filters', async ({ page }) => {
  await open(page, filesOf(500))
  await expect(row(page).getByTestId('chat-file-chip')).toHaveCount(6)
  const more = page.getByTestId('chat-files-more')
  await expect(more).toHaveText('+494 more')
  await expect(more).toHaveAttribute('aria-expanded', 'false')

  await more.click()
  await expect(more).toHaveText('Show fewer')
  const all = page.getByTestId('chat-files-all')
  const chips = all.getByTestId('chat-file-chip')
  await expect(chips).toHaveCount(100)
  // The next page comes when the end of the box scrolls into view.
  await all.getByTestId('chat-files-next').scrollIntoViewIfNeeded()
  await expect(chips).toHaveCount(200)
  const box = await all.locator('.cx-fchips__list').boundingBox()
  expect(box.height).toBeLessThanOrEqual(325)

  await all.getByTestId('chat-files-filter').fill('MODULE-0499')
  await expect(chips).toHaveCount(1)
  await chips.first().click()
  await expect(page.getByTestId('file-preview').getByRole('heading', { name: 'module-0499.csv' })).toBeVisible()

  await all.getByTestId('chat-files-filter').fill('nothing like this')
  await expect(all).toContainText('No file matches.')
  await more.click()
  await expect(all).toHaveCount(0)
  await expect(row(page).getByTestId('chat-file-chip')).toHaveCount(6)
})

test('the Files pane draws a long group a page at a time', async ({ page }) => {
  await open(page, filesOf(500))
  await page.getByTestId('chat-files-toggle').click()
  const pane = page.getByTestId('chat-files-pane')
  await expect(pane.getByTestId('chat-file-row')).toHaveCount(100)
  await pane.getByTestId('chat-files-pane-next').scrollIntoViewIfNeeded()
  await expect(pane.getByTestId('chat-file-row')).toHaveCount(200)
})
