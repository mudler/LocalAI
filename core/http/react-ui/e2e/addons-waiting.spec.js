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

async function open(page, list) {
  const s = { lists: 0, confirms: [] }
  let proposal = list[0] || null
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
  await mockAddons(page, { apps: [GDRIVE] })
  await page.route(`**${GDRIVE.ui.entry}`, route => route.fulfill({ contentType: 'text/javascript', body: 'export const createAddon = () => ({dispose() {}})' }))
  await page.route(/\/api\/addons\/proposals\?state=pending$/, (route) => {
    s.lists += 1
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
  })

  test('with no waiting change nothing is drawn', async ({ page }) => {
    const s = await open(page, [])
    await expect(page.locator('[data-app="gdrive"]').first()).toBeVisible()
    await expect.poll(() => s.lists).toBeGreaterThan(0)
    await expect(page.getByTestId('addons-waiting')).toHaveCount(0)
  })

  test('on a phone the list with its button fits the screen', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await open(page, [pending()])
    await expect(page.getByTestId('addons-waiting-row').getByTestId('addon-change-review')).toBeEnabled()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(0)
  })
})
