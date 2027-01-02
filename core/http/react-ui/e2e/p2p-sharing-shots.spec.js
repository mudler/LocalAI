import { test, expect } from './coverage-fixtures.js'
import { mockAdmin, mockSharing } from './p2p-share-fixtures.js'

// Screenshots of the sharing center for the pull request: the page, the Share
// modal and the worker-join (lender approval) modal, in the light and the dark
// theme. They run against the real UI with the sharing calls mocked, and write
// to SHOTS_DIR. They are skipped when SHOTS_DIR is not set.

const dir = process.env.SHOTS_DIR

// Let the modal and page transitions finish so the shots are not caught mid-fade.
const settle = page => page.waitForTimeout(700)

for (const theme of ['light', 'dark']) {
  test.describe(`sharing center screenshots, ${theme}`, () => {
    test.skip(!dir, 'SHOTS_DIR is not set')
    test.use({ viewport: { width: 1280, height: 900 } })

    test.beforeEach(async ({ page }) => {
      await page.addInitScript(t => { localStorage.setItem('theme', t); localStorage.setItem('localai-theme', t) }, theme)
      await mockAdmin(page)
      await mockSharing(page)
      await page.goto('/app/p2p/sharing')
      await expect(page.getByTestId('sharing-page')).toBeVisible({ timeout: 15_000 })
      await page.evaluate(t => document.documentElement.setAttribute('data-theme', t), theme)
      await expect(page.getByTestId('sharing-row-sh-1')).toBeVisible()
    })

    test('sharing center', async ({ page }) => {
      await settle(page)
      await page.screenshot({ path: `${dir}/sharing-center-${theme}.png`, fullPage: true })
      await page.getByTestId('sharing-tab-theirs').click()
      await expect(page.getByTestId('sharing-in-r-3')).toBeVisible()
      await settle(page)
      await page.screenshot({ path: `${dir}/shared-with-me-${theme}.png`, fullPage: true })
    })

    test('share modal', async ({ page }) => {
      await page.getByTestId('sharing-new').click()
      const modal = page.getByTestId('sharing-modal')
      await modal.getByTestId('sharing-kind-agent').click()
      await modal.getByTestId('sharing-modal-resource').selectOption('ag1')
      await modal.getByTestId('sharing-audience-peers').click()
      await modal.getByTestId('sharing-audience-list').getByLabel("Alex's laptop").check()
      await modal.getByTestId('sharing-tool-addon:notes').check()
      await settle(page)
      await page.screenshot({ path: `${dir}/share-modal-${theme}.png` })
    })

    test('worker join modal', async ({ page }) => {
      await page.getByTestId('sharing-lease-review').click()
      await expect(page.getByTestId('sharing-join-modal')).toBeVisible()
      await settle(page)
      await page.screenshot({ path: `${dir}/worker-join-modal-${theme}.png` })
    })
  })
}
