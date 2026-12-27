import { test, expect } from '@playwright/test'
import { MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'

// The Add-ons page lists the person's changes that wait for a confirmation (a
// write on a connection that asks first, or a tool that always asks), with the
// Review and confirm button that opens the host approval of each. The model of
// a chat tells the person to confirm in the chat or here; before, nothing here
// listed them. A decided change leaves the list; with none waiting, nothing is
// drawn. Routes are stubbed; that only the proposer's browser session confirms
// is tested in Go.

const PROPOSAL = 'prop-01JD.drive:7'
const DIGEST = 'sha256:4f2a'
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

// The tab hides or shows, as the browser reports it.
async function setVisibility(page, state) {
  await page.evaluate((v) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => v })
    document.dispatchEvent(new Event('visibilitychange'))
  }, state)
}

async function open(page, list) {
  const s = { lists: 0, confirms: [], list }
  let proposal = list[0] || null
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
  await mockAddons(page, { apps: [GDRIVE] })
  await page.route(`**${GDRIVE.ui.entry}`, route => route.fulfill({ contentType: 'text/javascript', body: 'export const createAddon = () => ({dispose() {}})' }))
  await page.route(/\/api\/addons\/proposals\?state=pending$/, (route) => {
    s.lists += 1
    if (s.list !== list) { list = s.list; proposal = list[0] || null }
    return route.fulfill({ json: { proposals: proposal && proposal.state === 'pending' ? list : [] } })
  })
  await page.route(/\/api\/addons\/proposals\/[^/?]+(\/confirm)?$/, (route) => {
    const req = route.request()
    const parts = new URL(req.url()).pathname.split('/')
    if (req.method() === 'GET') return route.fulfill({ json: proposal })
    s.confirms.push({ id: decodeURIComponent(parts.at(-2)), header: req.headers()['x-localai-confirm'], body: req.postDataJSON() })
    proposal = { ...proposal, state: 'applied' }
    return route.fulfill({ json: proposal })
  })
  await page.goto('/app/addons')
  return s
}

test.describe('Add-ons: changes that wait for a confirmation', () => {
  test('lists a waiting change, opens its approval, and drops it once confirmed', async ({ page }) => {
    const s = await open(page, [pending(), pending({ id: 'old', expiresAt: new Date(Date.now() - 60_000).toISOString() }), pending({ id: 'done', state: 'applied' })])
    const box = page.getByTestId('addons-waiting')
    await expect(box).toBeVisible()
    await expect(box.getByRole('heading')).toHaveText('1 change waits for your confirmation')
    const row = box.getByTestId('addons-waiting-row')
    await expect(row).toHaveCount(1)
    await expect(row).toHaveAttribute('data-proposal', PROPOSAL)
    await expect(row).toContainText('Google Drive')
    await expect(row).toContainText('with Work')
    await expect(row).toContainText('update-file')
    await row.getByTestId('addon-change-review').click()
    const frame = page.getByTestId('approval-frame')
    await expect(frame).toBeVisible()
    await expect(frame.getByTestId('approval-generic')).toContainText('New plan')
    await frame.getByTestId('approval-confirm').click()
    await expect.poll(() => s.confirms).toEqual([{ id: PROPOSAL, header: PROPOSAL, body: { digest: DIGEST } }])
    // The list is read again and the confirmed change has left it.
    await expect(page.getByTestId('addons-waiting')).toHaveCount(0)
    expect(s.lists).toBeGreaterThan(1)
    // The row is gone; the dialog it opened says the outcome, then closes by itself.
    await expect(frame.getByTestId('approval-done')).toHaveText('Done. The change was applied.')
    await expect(frame).toHaveCount(0, { timeout: 10_000 })
  })

  test('with no waiting change nothing is drawn', async ({ page }) => {
    const s = await open(page, [])
    await expect(page.locator('[data-app="gdrive"]').first()).toBeVisible()
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    await expect(page.getByTestId('addons-waiting')).toHaveCount(0)
  })

  test('a change that appears while the tab is hidden is listed when the tab shows again', async ({ page }) => {
    const s = await open(page, [])
    // Both readers (this page and the inbox) have read once.
    await expect.poll(() => s.lists).toBeGreaterThan(1)
    await setVisibility(page, 'hidden')
    await page.waitForTimeout(500)
    // The change is proposed elsewhere (another tab, an agent) meanwhile.
    s.list = [pending()]
    // Counter-check: a hidden tab reads nothing and draws nothing.
    const before = s.lists
    await page.waitForTimeout(500)
    expect(s.lists).toBe(before)
    await expect(page.getByTestId('addons-waiting')).toHaveCount(0)
    // Showing it again reads the list at once, not on the next minute.
    await setVisibility(page, 'visible')
    await expect(page.getByTestId('addons-waiting-row')).toHaveAttribute('data-proposal', PROPOSAL)
  })

  test('a change that a chat drew is listed at once', async ({ page }) => {
    const s = await open(page, [])
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    s.list = [pending()]
    await expect(page.getByTestId('addons-waiting')).toHaveCount(0)
    // The event the Review and confirm button of a chat card sends when it
    // draws a held change (ReviewChange in components/chat/ChangeNote.jsx).
    await page.evaluate((id) => window.dispatchEvent(new CustomEvent('localai:addon-proposal-waiting', { detail: { id } })), PROPOSAL)
    await expect(page.getByTestId('addons-waiting-row')).toHaveAttribute('data-proposal', PROPOSAL)
  })

  test('on a phone the list with its button fits the screen', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await open(page, [pending()])
    await expect(page.getByTestId('addons-waiting-row').getByTestId('addon-change-review')).toBeEnabled()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(0)
  })
})
