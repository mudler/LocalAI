import { test, expect } from './coverage-fixtures.js'
import { inboxButton, makeInbox, stubInbox } from './inbox-fixtures.js'
import { app, mockAddons } from './addons-fixtures.js'

// An add-on change that waits for the person's confirmation runs out after
// five minutes, so the inbox shows it at once: it counts in the badge of the
// inbox entry with the unread notifications, and the panel lists it with the
// same Review and confirm button as the chat card and the Add-ons page. A
// confirmed change leaves both. The routes are stubbed with the real answer
// form of GET /api/addons/proposals?state=pending ({proposals: [...]}).

const PROPOSAL = 'prop-01JD.drive:7'
const DIGEST = 'sha256:4f2a'
const AT = '2026-12-01T10:00:00Z'
const GDRIVE = app({
  id: 'gdrive', name: 'gdrive', title: 'Google Drive', icon: undefined, generation: 4,
  ui: { sdk: { min: 1, max: 2 }, entry: `/api/addons/gdrive/assets/${'b'.repeat(64)}/gdrive.js` },
})

function pending(extra = {}) {
  return {
    id: PROPOSAL, addonId: 'gdrive', state: 'pending', digest: DIGEST, connectionName: 'Work', awaitsPerson: true,
    expiresAt: new Date(Date.now() + 4 * 60_000).toISOString(),
    arguments: { tool: 'update-file' }, effects: { count: 1, sample: { file: 'Plan.md', text: 'New plan' } }, ...extra,
  }
}

// The held write as the chat stores it (see chats-change-review.spec.js).
function held(op) {
  const doc = {
    kind: 'proposal', tool: 'addon__gdrive__update-file',
    proposal: { id: op, addonId: 'gdrive', resourceId: '', action: 'write', digest: DIGEST, state: 'pending', count: 0, expiresAt: '0001-01-01T00:00:00Z', hold: 'write_mode_propose', connection: 'as Work' },
    note: `The add-on gdrive proposed a change (write, proposal ${op}). Nothing has been changed.`,
  }
  return `addon__gdrive__update-file: {"file":"Plan.md"}\n${JSON.stringify(doc)}`
}

async function serve(page, { list = [], unread = 0, history = null } = {}) {
  const s = { list, lists: 0, confirms: [] }
  await stubInbox(page, makeInbox(unread))
  await mockAddons(page, { apps: [GDRIVE] })
  await page.route(`**${GDRIVE.ui.entry}`, route => route.fulfill({ contentType: 'text/javascript', body: 'export const createAddon = () => ({dispose() {}})' }))
  if (history) {
    const detail = { id: 'c1', title: 'Drive plan', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: '', pending: [] }
    await page.route('**/api/chats/c1/events', route => route.abort())
    await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: history } }))
    await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  }
  await page.route(/\/api\/addons\/proposals\?state=pending$/, (route) => {
    s.lists += 1
    return route.fulfill({ json: { proposals: s.list.filter(p => p.state === 'pending') } })
  })
  await page.route(/\/api\/addons\/proposals\/[^/?]+(\/confirm)?$/, (route) => {
    const req = route.request()
    const parts = new URL(req.url()).pathname.split('/')
    const p = s.list[0]
    if (req.method() === 'GET') return route.fulfill({ json: p })
    s.confirms.push({ id: decodeURIComponent(parts.at(-2)), header: req.headers()['x-localai-confirm'], body: req.postDataJSON() })
    s.list = s.list.map(x => ({ ...x, state: 'applied' }))
    return route.fulfill({ json: s.list[0] })
  })
  return s
}

const count = (page) => page.locator('[data-testid="inbox-count"]:visible, [data-testid="mobile-inbox-count"]:visible')

async function setVisibility(page, state) {
  await page.evaluate((v) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => v })
    document.dispatchEvent(new Event('visibilitychange'))
  }, state)
}

test.describe('Inbox: add-on changes that wait for a confirmation', () => {
  test('the badge counts it, the panel lists it, and confirming removes it', async ({ page }) => {
    const s = await serve(page, { list: [pending()], unread: 1 })
    await page.goto('/app/chats/c1')
    // One unread notification and one waiting change.
    await expect(count(page)).toHaveText('2')
    await expect(inboxButton(page)).toHaveAccessibleName(/1 change waits for your confirmation/)
    await inboxButton(page).click()
    const box = page.getByTestId('inbox-addon-waiting')
    await expect(box).toBeVisible()
    await expect(box.getByRole('heading')).toHaveText('1 change waits for your confirmation')
    const row = box.getByTestId('inbox-addon-waiting-row')
    await expect(row).toHaveCount(1)
    await expect(row).toHaveAttribute('data-proposal', PROPOSAL)
    await expect(row).toContainText('Google Drive')
    await expect(row).toContainText('with Work')
    const review = row.getByTestId('addon-change-review')
    await expect(review).toHaveText('Review and confirm')
    await review.click()
    const frame = page.getByTestId('approval-frame')
    await expect(frame).toBeVisible()
    await frame.getByTestId('approval-confirm').click()
    await expect.poll(() => s.confirms).toEqual([{ id: PROPOSAL, header: PROPOSAL, body: { digest: DIGEST } }])
    // Read again after the decision: the change is gone from the badge and the panel.
    await expect(count(page)).toHaveText('1')
    await expect(page.getByTestId('inbox-addon-waiting')).toHaveCount(0)
    // The row is gone; the dialog it opened says the outcome, then closes by itself.
    await expect(frame.getByTestId('approval-done')).toHaveText('Done. The change was applied.')
    await expect(frame).toHaveCount(0, { timeout: 10_000 })
  })

  test('nothing waiting: the badge counts the unread notifications only and the panel has no such part', async ({ page }) => {
    const s = await serve(page, { list: [pending({ id: 'old', expiresAt: new Date(Date.now() - 60_000).toISOString() })], unread: 1 })
    await page.goto('/app/chats/c1')
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    await expect(count(page)).toHaveText('1')
    await inboxButton(page).click()
    await expect(page.getByTestId('inbox-panel')).toBeVisible()
    await expect(page.getByTestId('inbox-addon-waiting')).toHaveCount(0)
  })

  test('a change proposed while the tab was hidden counts when the tab shows again', async ({ page }) => {
    const s = await serve(page, { list: [] })
    await page.goto('/app/chats/c1')
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    await expect(count(page)).toHaveCount(0)
    s.list = [pending()]
    await setVisibility(page, 'hidden')
    await setVisibility(page, 'visible')
    await expect(count(page)).toHaveText('1')
  })

  test('a held change a chat draws counts at once, not on the next minute', async ({ page }) => {
    const history = [
      { seq: 1, turn: 1, role: 'user', text: 'Update the plan in my Drive.', at: AT },
      { seq: 2, turn: 1, role: 'tool', text: held(PROPOSAL), at: AT },
      { seq: 3, turn: 1, role: 'assistant', text: 'The change waits for your confirmation.', at: AT },
    ]
    const s = await serve(page, { list: [], history })
    // The inbox reads once on another page and finds nothing; the change is
    // made after that read, and the chat that made it is opened next.
    await page.goto('/app/addons')
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    await page.waitForLoadState('networkidle')
    await expect(count(page)).toHaveCount(0)
    s.list = [pending()]
    const before = s.lists
    await page.evaluate(() => { window.history.pushState({}, '', '/app/chats/c1'); window.dispatchEvent(new PopStateEvent('popstate')) })
    await expect(page.locator('[data-testid="addon-change-card"][data-addon="gdrive"]').getByTestId('addon-change-review')).toBeVisible()
    await expect(count(page)).toHaveText('1')
    expect(s.lists).toBeGreaterThan(before)
  })

  test('on a phone the panel with the waiting change fits the screen', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await serve(page, { list: [pending()] })
    await page.goto('/app/chats/c1')
    await expect(count(page)).toHaveText('1')
    await inboxButton(page).click()
    await expect(page.getByTestId('inbox-addon-waiting-row').getByTestId('addon-change-review')).toBeEnabled()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(0)
  })

  test('on a phone pressing review opens the approval frame on top', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await serve(page, { list: [pending()] })
    await page.goto('/app/chats/c1')
    await inboxButton(page).click()
    await page.getByTestId('inbox-addon-waiting-row').getByTestId('addon-change-review').click()
    const frame = page.getByTestId('approval-frame')
    await expect(frame).toBeVisible()
    // On top: the confirm button is the element under its own centre, not the inbox sheet.
    const confirm = frame.getByTestId('approval-confirm')
    await expect(confirm).toBeVisible()
    const onTop = await confirm.evaluate(el => {
      const r = el.getBoundingClientRect()
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
      return hit === el || el.contains(hit)
    })
    expect(onTop).toBe(true)
  })
})
