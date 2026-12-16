import { test, expect } from '@playwright/test'
import { MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'

// What someone shared with a person in an add-on the person may not use is
// shown with the reason, on the Add-ons page.

const BLOCKED = [
  { addonId: 'tables', title: 'Tables', titles: { it: 'Tabelle' }, count: 2, owners: ['Alice'] },
  { addonId: 'vault', title: 'Vault', count: 1 },
]

async function open(page, apps, blockedShares) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
  await mockAddons(page, { apps, appsList: () => ({ status: 200, json: { apps, blockedShares } }) })
  await page.goto('/app/addons')
}

test.describe('Add-ons: shares in add-ons the person may not use', () => {
  test('one row per add-on says who shared how many items, and why they do not show', async ({ page }) => {
    await open(page, [app()], BLOCKED)
    const rows = page.getByTestId('addons-blocked-shares').getByRole('listitem')
    await expect(rows).toHaveCount(2)
    await expect(rows.nth(0).locator('.ui-callout__title')).toHaveText('Tables')
    await expect(rows.nth(1).locator('.ui-callout__title')).toHaveText('Vault')
    await expect(rows.nth(0)).toContainText('Alice shared 2 items with you.')
    await expect(rows.nth(0)).toContainText('You do not have access to this add-on; ask an administrator.')
    await expect(rows.nth(1)).toContainText('Someone shared 1 item with you.')
  })

  test('the rows show to a person who may use no add-on', async ({ page }) => {
    await open(page, [], BLOCKED.slice(0, 1))
    await expect(page.getByTestId('addons-blocked-shares')).toContainText('Alice shared 2 items with you.')
  })

  test('nothing is added without such a share, and a phone does not scroll sideways', async ({ page }) => {
    await open(page, [app()], undefined)
    await expect(page.locator('[data-testid="addon-tile"][data-app="notes"]')).toBeVisible()
    await expect(page.getByTestId('addons-blocked-shares')).toHaveCount(0)
    await page.setViewportSize({ width: 390, height: 800 })
    await open(page, [app()], BLOCKED)
    await expect(page.getByTestId('addons-blocked-shares')).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  })
})
