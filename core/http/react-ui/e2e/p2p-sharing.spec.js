import { test, expect } from './coverage-fixtures.js'
import { mockAdmin, mockSharing, DEVICE_PEER } from './p2p-share-fixtures.js'

// Cluster -> Sharing, the sharing center: the two tabs, the device cards, the
// Share modal (kind, resource, audience, access), revoke, and the approval of
// a worker join. Light and dark, and the states of loading and failure.

async function openSharing(page, options = {}) {
  await mockAdmin(page)
  const state = await mockSharing(page, options)
  await page.goto('/app/p2p/sharing')
  await expect(page.getByTestId('sharing-page')).toBeVisible({ timeout: 15_000 })
  return state
}

test.describe('Sharing center', () => {
  test('lists what this instance shares, with audience, access and state', async ({ page }) => {
    await openSharing(page)
    const mine = page.getByTestId('sharing-mine')
    await expect(mine.getByTestId('sharing-row-sh-1')).toContainText('Reports')
    await expect(mine.getByTestId('sharing-row-sh-1')).toContainText('Every paired instance')
    await expect(mine.getByTestId('sharing-row-sh-2')).toContainText('1 tool')
    await expect(mine.getByTestId('sharing-row-sh-2')).toContainText('1 instance')
    await expect(mine.getByTestId('sharing-row-sh-3')).toContainText('1 group')
    await expect(mine.getByTestId('sharing-row-sh-4')).toContainText('Paused')
    await expect(page.getByTestId('p2p-tabs').getByRole('link', { name: 'Sharing' })).toHaveAttribute('aria-current', 'page')
  })

  test('shows a card for each device with what flows both ways', async ({ page }) => {
    await openSharing(page)
    const card = page.getByTestId(`sharing-device-${DEVICE_PEER}`)
    await expect(card).toContainText("Alex's laptop")
    await expect(card.getByTestId('sharing-device-out')).toContainText('You share 4')
    await expect(card.getByTestId('sharing-device-in')).toContainText('Shares with you 2')
  })

  test('shows what the peers share, and mounts a folder', async ({ page }) => {
    const state = await openSharing(page)
    await page.getByTestId('sharing-tab-theirs').click()
    const theirs = page.getByTestId('sharing-theirs')
    await expect(theirs.getByTestId('sharing-in-r-1')).toContainText('Photos')
    await expect(theirs.getByTestId('sharing-in-r-2')).toContainText('1 tool')
    await expect(theirs.getByTestId('sharing-chat-r-2')).toHaveAttribute('href', new RegExp(`/app/agents/remote/${DEVICE_PEER}/r-2`))
    await expect(theirs.getByTestId('sharing-in-r-3')).toContainText('Lab GPU')
    await expect(theirs).toContainText('Not reachable')
    await theirs.getByTestId('sharing-mount-r-1').click()
    await expect.poll(() => state.calls.filter(c => c.method === 'POST' && c.path === '/shares/remote/mounts').length).toBe(1)
  })

  test('shares a collection with chosen peers from the Share modal', async ({ page }) => {
    const state = await openSharing(page)
    await page.getByTestId('sharing-new').click()
    const modal = page.getByTestId('sharing-modal')
    await modal.getByTestId('sharing-kind-collection').click()
    await modal.getByTestId('sharing-modal-resource').selectOption('Manuals')
    await expect(modal.getByTestId('sharing-modal-access')).toHaveText('Read')
    await modal.getByTestId('sharing-audience-peers').click()
    await expect(modal.getByTestId('sharing-modal-save')).toBeDisabled()
    await modal.getByTestId('sharing-audience-list').getByLabel("Alex's laptop").check()
    await modal.getByTestId('sharing-modal-save').click()
    await expect.poll(() => state.calls.find(c => c.method === 'POST' && c.path === '/shares')?.body).toEqual({
      kind: 'collection', ref: 'Manuals', audience: { mode: 'peers', peers: [DEVICE_PEER] },
    })
  })

  test('names the tools of an agent share', async ({ page }) => {
    const state = await openSharing(page)
    await page.getByTestId('sharing-new').click()
    const modal = page.getByTestId('sharing-modal')
    await modal.getByTestId('sharing-kind-agent').click()
    await modal.getByTestId('sharing-modal-resource').selectOption('ag1')
    await expect(modal.getByTestId('sharing-tools')).toContainText('notes')
    await modal.getByTestId('sharing-tool-addon:notes').check()
    await modal.getByTestId('sharing-modal-save').click()
    await expect.poll(() => state.calls.find(c => c.method === 'POST' && c.path === '/shares')?.body?.params).toEqual({ tools: ['addon:notes'] })
  })

  test('pauses a share and revokes another after a confirmation', async ({ page }) => {
    const state = await openSharing(page)
    await page.getByTestId('sharing-toggle-sh-1').click()
    await expect.poll(() => state.calls.find(c => c.method === 'PATCH' && c.path === '/shares/sh-1')?.body).toEqual({ state: 'paused' })
    await page.getByTestId('sharing-revoke-sh-2').click()
    await expect(page.getByTestId('sharing-revoke-dialog')).toBeVisible()
    await page.getByTestId('sharing-revoke-confirm').click()
    await expect.poll(() => state.calls.filter(c => c.method === 'DELETE' && c.path === '/shares/sh-2').length).toBe(1)
    await expect(page.getByTestId('sharing-row-sh-2')).toHaveCount(0)
  })

  test('approves a worker join with the caps the lender chose', async ({ page }) => {
    const state = await openSharing(page)
    await expect(page.getByTestId('sharing-lease-banner')).toBeVisible()
    await page.getByTestId('sharing-lease-review').click()
    const modal = page.getByTestId('sharing-join-modal')
    await expect(modal.getByTestId('sharing-join-resources')).toContainText('24 GB')
    await modal.getByTestId('sharing-join-vram').fill('8')
    await modal.getByTestId('sharing-join-approve').click()
    await expect.poll(() => state.calls.find(c => c.path === '/leases/ls-1')?.body).toEqual({ decision: 'approve', caps: { max_vram_gb: 8, max_parallel: 0 } })
  })

  test('shows an empty state, and an error with a retry', async ({ page }) => {
    await mockAdmin(page)
    await mockSharing(page, { shares: [], peers: [], leases: [] })
    await page.goto('/app/p2p/sharing')
    await expect(page.getByTestId('sharing-mine-empty')).toBeVisible({ timeout: 15_000 })
    await page.route('**/api/p2p/shares', route => route.fulfill({ status: 500, json: { error: { message: 'boom' } } }))
    await page.reload()
    await expect(page.getByRole('alert')).toBeVisible({ timeout: 15_000 })
  })

  test('renders in the dark theme', async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('theme', 'dark'))
    await openSharing(page)
    await expect(page.getByTestId('sharing-mine')).toBeVisible()
  })
})
