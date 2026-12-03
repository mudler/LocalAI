import { test, expect } from '@playwright/test'
import { ADMIN, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// An add-on the server requires: the page draws no control that turns it off,
// removes it or purges its data, and says why. The refusal itself is the
// owner's and is covered by the Go specs; the routes here are stand-ins.

const shots = process.env.REQUIRED_SHOTS
const REQUIRED = 'This server requires this add-on, so it cannot be turned off or removed.'

const adminOf = (id, required) => ({ canStart: false, canStop: !required, required, managementUrl: `/app/addons?manage=${id}` })
const addon = (id, title, required) => app({ id, name: id, title, admin: adminOf(id, required), icon: undefined, mainPage: undefined })
const record = (id, title, required) => installedAddon({ id, title, required, icon: undefined, mainPage: undefined })
const tile = (page, id) => page.locator(`[data-testid="addon-tile"][data-app="${id}"]`)

async function scene(page, state = 'ready') {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN) }))
  await mockAddons(page, {
    apps: [addon('fixture-distro', 'Distro', true), addon('notes', 'Notes', false)],
    installed: [record('fixture-distro', 'Distro', true), record('notes', 'Notes', false)],
  })
  await page.route(/\/api\/addons\/[^/]+\/recovery$/, route => route.fulfill({ json: { addonId: 'fixture-distro', state, mode: 'named-user', backups: [{ id: 'b1', created: '2026-10-01T00:00:00Z', verification: 'verified', mode: 'named-user', size: 10 }], previousCopies: 0 } }))
}

test('a required add-on has no turn off, remove or purge control', async ({ page }) => {
  await scene(page)
  await page.goto('/app/addons?manage=fixture-distro')
  const pane = page.getByTestId('addon-detail')
  await expect(pane.getByTestId('pane-required')).toHaveText(REQUIRED)
  await expect(pane.getByRole('button', { name: 'Turn off' })).toHaveCount(0)
  await expect(pane.getByTestId('pane-remove')).toHaveCount(0)
  await expect(pane.getByTestId('recovery-required')).toBeVisible()
  await expect(pane.getByTestId('recovery-purge')).toHaveCount(0)
  if (shots) await page.screenshot({ path: `${shots}/required-pane.png` })
  await tile(page, 'fixture-distro').getByRole('button', { name: /Distro/ }).last().click()
  await expect(page.getByRole('menuitem', { name: 'Show in sidebar' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Remove' })).toHaveCount(0)
})

test('an add-on that is not required keeps its controls', async ({ page }) => {
  await scene(page)
  await page.goto('/app/addons?manage=notes')
  const pane = page.getByTestId('addon-detail')
  await expect(pane.getByRole('button', { name: 'Turn off' })).toBeVisible()
  await expect(pane.getByTestId('pane-remove')).toBeVisible()
  await expect(pane.getByTestId('pane-required')).toHaveCount(0)
  await expect(pane.getByTestId('recovery-purge')).toBeVisible()
  await tile(page, 'notes').getByRole('button', { name: /Notes/ }).last().click()
  await expect(page.getByRole('menuitem', { name: 'Remove' })).toBeVisible()
})

test('a running required add-on can be restored, and the dialog says it restarts', async ({ page }) => {
  await scene(page)
  await page.goto('/app/addons?manage=fixture-distro')
  await page.getByTestId('recovery-restore').click()
  const dialog = page.getByTestId('recovery-restore-dialog')
  await expect(dialog.getByTestId('restore-restarts')).toBeVisible()
  await dialog.getByTestId('recovery-confirm-input').fill('fixture-distro')
  await expect(page.getByRole('alertdialog').getByRole('button', { name: 'Restore' })).toBeEnabled()
})

test('a required add-on that needs recovery offers a purge of its data only', async ({ page }) => {
  await scene(page, 'needs-recovery')
  await page.goto('/app/addons?manage=fixture-distro')
  await page.getByTestId('recovery-purge').click()
  const dialog = page.getByTestId('recovery-purge-dialog')
  await expect(dialog.getByTestId('scope-data')).toBeChecked()
  await expect(dialog.getByTestId('scope-backups')).toHaveCount(0)
  await expect(dialog.getByTestId('scope-copies')).toHaveCount(0)
  await dialog.getByTestId('recovery-confirm-input').fill('fixture-distro')
  await expect(page.getByRole('alertdialog').getByRole('button', { name: 'Purge' })).toBeEnabled()
})
