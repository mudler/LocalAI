import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The card of a change of where an add-on reaches the person (the delivery
// tool), with the API stubbed: what it shows, that Confirm names the proposal
// in its header, and Cancel. That the server takes only the person's own tab is
// tested in Go.

const AT = '2026-12-17T09:00:00Z'
const content = {
  op: 'add', addon: 'notes', addonName: 'Notes', place: 'abc', item: { name: 'ops', type: 'channel', bot: 'Bender' },
  answer: 'me', before: [{ type: 'inbox' }], after: [{ type: 'inbox' }, { name: 'ops', type: 'channel', bot: 'Bender' }], state: 'x',
}

async function serve(page, change = content) {
  const s = { status: 'pending', calls: [], header: null }
  const view = () => ({
    id: 'p1', v: 1, kind: 'delivery', scope: 'user', target: 'delivery/notes', content: JSON.stringify(change),
    summary: 'Send Notes messages to ops · Bender', status: s.status, created: AT, expires: '2099-01-01T00:00:00Z', source: { chat: 'c1' },
  })
  await mockChat(page)
  const detail = { id: 'c1', title: 'Delivery', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: 'done', pending: [] }
  const messages = [
    { seq: 1, turn: 1, role: 'user', text: 'Send Notes to ops.', at: AT },
    { seq: 2, turn: 1, role: 'tool', text: 'delivery: stored', card: { kind: 'change_proposal', id: 'p1' }, at: AT },
    { seq: 3, turn: 1, role: 'assistant', text: 'Please confirm.', at: AT },
  ]
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...detail, pending: undefined }], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.route(/\/api\/chats\/changes\/p1(\/[a-z]+)?$/, (route) => {
    const req = route.request()
    const verb = new URL(req.url()).pathname.split('/').pop()
    if (verb === 'confirm') { s.status = 'applied'; s.header = req.headers()['x-localai-confirm'] }
    if (verb === 'dismiss') s.status = 'dismissed'
    if (verb !== 'p1') s.calls.push(verb)
    return route.fulfill({ json: view() })
  })
  return s
}

const card = (page) => page.getByTestId('change-proposal')

async function open(page, change) {
  const s = await serve(page, change)
  await page.goto('/app/chats/c1')
  await expect(card(page)).toHaveAttribute('data-state', 'pending')
  return s
}

test('says that the places changed when the change is out of date', async ({ page }) => {
  const s = await serve(page)
  s.status = 'stale'
  await page.goto('/app/chats/c1')
  await expect(card(page)).toHaveAttribute('data-state', 'stale')
  await expect(card(page).getByTestId('change-why')).toHaveText('The places changed after this was proposed, so nothing was saved.')
})

test('shows the add-on, the place, before and after, and confirms from the tab', async ({ page }) => {
  const s = await open(page)
  await expect(card(page)).toContainText('Send Notes messages to ops · Bender?')
  await expect(card(page)).toContainText('Nothing changes until you confirm.')
  await expect(card(page).locator('[data-row="delivery-before"]')).toContainText('LocalAI notifications')
  await expect(card(page).locator('[data-row="delivery-after"]')).toContainText('LocalAI notifications, ops · Bender')
  await expect(card(page).locator('[data-row="delivery-answer"]')).toContainText('Only you')
  await expect(page.getByTestId('change-choose-another')).toBeVisible()
  await card(page).getByRole('button', { name: 'Confirm' }).click()
  await expect.poll(() => s.calls).toEqual(['confirm'])
  expect(s.header).toBe('p1')
})

test('Cancel dismisses the proposal', async ({ page }) => {
  const s = await open(page)
  await card(page).getByRole('button', { name: 'Cancel' }).click()
  await expect.poll(() => s.calls).toEqual(['dismiss'])
})

test('says who can read there, what the add-on may send and what Everyone means', async ({ page }) => {
  await open(page, { ...content, answer: 'everyone' })
  await expect(card(page)).toContainText('people you have not verified')
  await expect(card(page)).toContainText('Notes may send any of its messages there')
  await expect(card(page)).toContainText('any member can then approve work in your name')
})

test('a change of who may answer says the old and the new level', async ({ page }) => {
  const item = { name: 'ops', type: 'channel', bot: 'Bender' }
  await open(page, { ...content, answer: 'everyone', oldAnswer: 'me', before: [{ ...item, answer: 'me' }], after: [{ ...item, answer: 'everyone' }] })
  await expect(card(page)).toContainText('Change who may answer Notes in ops · Bender: from only you to everyone in the chat?')
  await expect(card(page).locator('[data-row="delivery-before"]')).toContainText('ops · Bender (only you)')
  await expect(card(page).locator('[data-row="delivery-after"]')).toContainText('ops · Bender (everyone in the chat)')
})

test('a removal offers no other place', async ({ page }) => {
  await open(page, { ...content, op: 'remove', after: [{ type: 'inbox' }], defaults: ['Bender'] })
  await expect(card(page)).toContainText('Bender is a default connection of Notes and still gets its messages.')
  await expect(card(page)).toContainText('Stop sending Notes messages to ops · Bender?')
  await expect(page.getByTestId('change-choose-another')).toHaveCount(0)
})

test('a removal says that the add-on\'s own settings may still send', async ({ page }) => {
  await open(page, { ...content, op: 'remove', after: [{ type: 'inbox' }] })
  await expect(card(page)).toContainText('Notes’s own settings may still send there or elsewhere.')
})
