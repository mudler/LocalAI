import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'
import { app } from './addons-fixtures.js'

// A write of an add-on whose connection asks first is held: the chat stores
// only the reference of the proposal. The card of that change opens the host's
// approval frame for exactly that proposal, and Confirm there is the host's
// confirm route. A change made at once has no such button. The routes of the
// server are stubbed; that the server accepts a confirmation only from the
// proposer's browser session is tested in Go.

const AT = '2026-12-01T10:00:00Z'
const PROPOSAL = 'prop-01JD.drive:7'
const DIGEST = 'sha256:4f2a'

const GDRIVE = app({
  id: 'gdrive', name: 'gdrive', title: 'Google Drive', icon: undefined, generation: 4,
  ui: { sdk: { min: 1, max: 2 }, entry: `/api/addons/gdrive/assets/${'b'.repeat(64)}/gdrive.js` },
})

// The entry as the server stores it for a held write (studioAddonText in
// core/application/addon_gateway.go; its exact form is pinned by a fixture
// that a Go test and tests/unit/chatchange.test.mjs share).
function held(op) {
  const doc = {
    kind: 'proposal', tool: 'addon__gdrive__update-file',
    proposal: { id: op, addonId: 'gdrive', resourceId: '', action: 'write', digest: DIGEST, state: 'pending', count: 0, expiresAt: '0001-01-01T00:00:00Z', hold: 'write_mode_propose', connection: 'as Work' },
    note: `The add-on gdrive proposed a change (write, proposal ${op}). It will be made as Work; say which connection in your message. Nothing has been changed. Do not say the change was made.`,
  }
  return `addon__gdrive__update-file: {"file":"Plan.md"}\n${JSON.stringify(doc)}`
}

// The entry the host notes in the chat once the person confirmed the held
// change in the browser (AppliedOutputResult): same operation ID.
function confirmedEntry(op) {
  const doc = { kind: 'applied', tool: 'addon__gdrive__update-file', applied: { id: op, addonId: 'gdrive', action: 'write', count: 1, undoable: false, reason: 'the add-on keeps no change set for it' }, note: 'The person confirmed this change in the web UI. The change was made.' }
  return `addon__gdrive__update-file: confirmed\n${JSON.stringify(doc)}`
}

function applied(op) {
  const doc = { kind: 'applied', tool: 'addon__gdrive__create-file', applied: { id: op, addonId: 'gdrive', action: 'write', count: 1, undoable: false, reason: 'the add-on keeps no change set for it' }, note: 'n' }
  return `addon__gdrive__create-file: {"name":"Notes.md"}\n${JSON.stringify(doc)}`
}

function storedProposal(extra = {}) {
  return {
    id: PROPOSAL, addonId: 'gdrive', state: 'pending', digest: DIGEST, connectionName: 'Work',
    expiresAt: new Date(Date.now() + 4 * 60_000).toISOString(),
    arguments: { tool: 'update-file' }, effects: { count: 1, sample: { file: 'Plan.md', text: 'New plan' } }, ...extra,
  }
}

async function openTurn(page, toolText, { apps = [GDRIVE] } = {}) {
  const s = { proposalReads: [], confirms: [] }
  await mockChat(page)
  const detail = { id: 'c1', title: 'Drive plan', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: '', pending: [] }
  const history = [
    { seq: 1, turn: 1, role: 'user', text: 'Update the plan in my Drive.', at: AT },
    { seq: 2, turn: 1, role: 'tool', text: toolText, at: AT },
    { seq: 3, turn: 1, role: 'assistant', text: 'The change waits for your confirmation.', at: AT },
  ]
  await page.route('**/api/chats/c1/events', route => route.abort())
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: s.confirms.length ? [...history, { seq: 4, turn: 1, role: 'tool', text: confirmedEntry(PROPOSAL), at: AT }] : history } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [detail], persistent: true, files: true, files_reason: '' } }))
  await page.route(/\/api\/addons\/apps$/, route => route.fulfill({ json: { apps } }))
  await page.route(`**${GDRIVE.ui.entry}`, route => route.fulfill({ contentType: 'text/javascript', body: 'export const createAddon = () => ({dispose() {}})' }))
  let proposal = storedProposal()
  await page.route(/\/api\/addons\/proposals\/[^/]+(\/confirm)?$/, (route) => {
    const req = route.request()
    const parts = new URL(req.url()).pathname.split('/')
    if (req.method() === 'GET') {
      s.proposalReads.push(decodeURIComponent(parts.at(-1)))
      return route.fulfill({ json: proposal })
    }
    s.confirms.push({ id: decodeURIComponent(parts.at(-2)), header: req.headers()['x-localai-confirm'], body: req.postDataJSON() })
    proposal = { ...proposal, state: 'applied' }
    return route.fulfill({ json: proposal })
  })
  await page.goto('/app/chats/c1')
  return s
}

const card = (page) => page.locator('[data-testid="addon-change-card"][data-addon="gdrive"]')

// The card in both themes, for review; the files go to test-results.
async function shoot(page, name) {
  for (const theme of ['light', 'dark']) {
    await page.evaluate((t) => document.documentElement.setAttribute('data-theme', t), theme)
    await page.waitForTimeout(500)
    await card(page).screenshot({ path: `test-results/change-review-${name}-${theme}.png` })
  }
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'light'))
}

test.describe('Chat: a held add-on change', () => {
  test('opens the approval of its proposal from the chat, and Confirm confirms exactly that proposal', async ({ page }) => {
    const s = await openTurn(page, held(PROPOSAL))
    // The card says the change waits; it was neither made nor failed, and the
    // step says it was proposed, not changed.
    await expect(card(page).getByText('1 change waits for your confirmation')).toBeVisible()
    const step = page.getByTestId('chat-activity').locator('.cx-fold__label')
    await expect(step).toContainText('Proposed')
    await expect(step).not.toContainText('Changed')
    await expect(card(page).getByText('Google Drive · 1 not applied', { exact: true })).toBeVisible()
    const review = card(page).getByTestId('addon-change-review')
    await expect(review).toHaveText('Review and confirm')
    await expect(review).toBeEnabled()
    expect(s.proposalReads).toEqual([])
    await shoot(page, 'held')
    await review.click()
    const frame = page.getByTestId('approval-frame')
    await expect(frame).toHaveCount(1)
    await expect(frame).toBeVisible()
    await expect(frame).toHaveAttribute('data-state', 'pending')
    await expect(frame.getByTestId('approval-connection')).toContainText('Work')
    await expect(frame.getByTestId('approval-generic')).toContainText('New plan')
    // Only that proposal is read (a development build mounts the frame twice).
    expect(s.proposalReads.length).toBeGreaterThan(0)
    expect(new Set(s.proposalReads)).toEqual(new Set([PROPOSAL]))
    await frame.getByTestId('approval-confirm').click()
    await expect.poll(() => s.confirms).toEqual([{ id: PROPOSAL, header: PROPOSAL, body: { digest: DIGEST } }])
    // The chat reads its entries again (the host noted the confirmation at its
    // end): the card of the turn that left the change waiting draws it as made
    // and offers no Review any more.
    await expect(card(page).first().getByText('Made 1 change')).toBeVisible()
    await expect(card(page).getByText('1 change waits for your confirmation')).toHaveCount(0)
    await expect(card(page).getByTestId('addon-change-review')).toHaveCount(0)
    // The button that opened the approval is gone; the dialog says the
    // outcome, then closes by itself.
    await expect(frame.getByTestId('approval-done')).toHaveText('Done. The change was applied.')
    await expect(frame).toHaveCount(0, { timeout: 10_000 })
  })

  test('on a phone the card with its button fits the screen', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await openTurn(page, held(PROPOSAL))
    await expect(card(page).getByTestId('addon-change-review')).toBeEnabled()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(0)
    await shoot(page, 'held-phone')
  })

  test('with the add-on off, the button is off and says why, and nothing is read', async ({ page }) => {
    const s = await openTurn(page, held(PROPOSAL), { apps: [{ ...GDRIVE, enabled: false, state: 'stopped' }] })
    await expect(card(page).getByTestId('addon-change-review')).toBeDisabled()
    await expect(card(page).getByTestId('addon-change-review-why')).toContainText('cannot be opened from the chat')
    await expect(page.getByTestId('approval-frame')).toHaveCount(0)
    expect(s.proposalReads).toEqual([])
  })

  test('a change made at once has no Review button', async ({ page }) => {
    const s = await openTurn(page, applied('o-gd-1'))
    await expect(card(page).getByText('Made 1 change')).toBeVisible()
    await card(page).getByTestId('addon-change-toggle').click()
    await expect(card(page).getByTestId('addon-change-call')).toHaveAttribute('data-state', 'done')
    await expect(page.getByTestId('addon-change-review')).toHaveCount(0)
    expect(s.proposalReads).toEqual([])
  })
})
