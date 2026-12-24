import { test, expect } from './coverage-fixtures.js'
import { MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'

// Ad blockers (uBlock Origin with EasyList, for example) hide elements on every
// site by generic cosmetic rules such as .ad-card, .ad-section, .ad-tile and
// [id^="ad-"]. The Add-ons page used class names with an "ad-" prefix and went
// blank for those users (#13433). The rule below stands in for those filters.
const COSMETIC_FILTER = '[class^="ad-"], [class*=" ad-"], [id^="ad-"] { display: none !important; }'

test.describe('Add-ons page under an ad blocker', () => {
  test.beforeEach(async ({ page }) => {
    await page.addInitScript(css => {
      const add = () => {
        const style = document.createElement('style')
        style.dataset.testCosmeticFilter = ''
        style.textContent = css
        document.head.appendChild(style)
      }
      if (document.head) add()
      else document.addEventListener('DOMContentLoaded', add)
    }, COSMETIC_FILTER)
    await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
    await page.route('**/api/features', route => route.fulfill({ json: { addon_navigation: true } }))
    await page.route('**/api/addons/builtin', route => route.fulfill({ json: { builtin: [] } }))
    await page.route('**/api/addons/pins', route => route.fulfill({ json: [] }))
    await page.route('**/api/addons/pins/global', route => route.fulfill({ json: [] }))
    await page.route('**/api/addons/pins/dismissed', route => route.fulfill({ json: [] }))
    await mockAddons(page, { apps: [app({ id: 'notes', title: 'Notes', description: 'Keep notes.', state: 'running', mainPage: '/app/addons/notes/home', tools: ['add'], toolCount: 1 })] })
  })

  test('keeps the add-on list visible', async ({ page }) => {
    await page.goto('/app/addons')
    await expect(page.locator('style[data-test-cosmetic-filter]')).toHaveCount(1)
    const tile = page.locator('[data-testid="addon-tile"][data-app="notes"]')
    await expect(tile).toBeVisible()
    await expect(tile).toContainText('Keep notes.')
  })

  test('keeps the details of an add-on visible', async ({ page }) => {
    await page.goto('/app/addons?detail=notes')
    await expect(page.getByRole('tabpanel')).toBeVisible()
  })

  test('no element of the list or of a page has a class or an id that such a filter hides', async ({ page }) => {
    const hidden = () => page.evaluate(() => Array.from(document.querySelectorAll('[class^="ad-"], [class*=" ad-"], [id^="ad-"]')).map(el => el.className || el.id))
    await page.goto('/app/addons')
    await expect(page.locator('[data-testid="addon-tile"][data-app="notes"]')).toBeVisible()
    expect(await hidden()).toEqual([])
    await page.goto('/app/addons/notes')
    await expect(page.getByTestId('addon-detail')).toBeVisible()
    expect(await hidden()).toEqual([])
  })
})
