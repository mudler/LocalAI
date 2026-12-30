import { test, expect } from '@playwright/test'
import { ADMIN, MEMBER, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// The data an uninstall kept: the Add-ons page lists it for an administrator
// and purges it with the dialog of the add-on page. The answers and the
// refusals are the owner's and are covered by the Go specs; the routes here
// are stand-ins.

const shots = process.env.RETAINED_SHOTS

const kept = (over = {}) => ({ id: 'tables', title: 'Tables', version: '0.1.0', sourceId: 'main', hasData: true, storage: { bytes: 12288, truncated: false }, backups: 0, backupBytes: 0, previousCopies: 0, ...over })

async function scene(page, { user = ADMIN, permissions = {}, retained = [kept()], ...options } = {}) {
  const log = { reads: 0, purges: [] }
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, permissions) }))
  const state = await mockAddons(page, options)
  state.retained = retained
  await page.route('**/api/addons/recovery/retained', route => {
    log.reads += 1
    return route.fulfill(state.retainedAnswer || { json: { addons: state.retained } })
  })
  await page.route(/\/api\/addons\/[^/]+\/purge$/, route => {
    const id = new URL(route.request().url()).pathname.split('/').at(-2)
    const body = JSON.parse(route.request().postData())
    log.purges.push({ id, body, confirm: route.request().headers()['x-localai-confirm'] })
    if (state.purgeAnswer) return route.fulfill(state.purgeAnswer)
    state.retained = state.retained
      .map(a => (a.id !== id ? a : { ...a, ...(body.scope.data ? { hasData: false, storage: { bytes: 0, truncated: false } } : {}), ...(body.scope.backups ? { backups: 0, backupBytes: 0 } : {}), ...(body.scope.recoveryCopies ? { previousCopies: 0 } : {}) }))
      .filter(a => a.hasData || a.backups || a.previousCopies)
    return route.fulfill({ json: { addonId: id, scope: body.scope, at: '2026-12-01T00:00:00Z', resources: 1, warnings: ['The data is gone.'] } })
  })
  return { state, log }
}

const row = (page, id = 'tables') => page.getByTestId('retained-data').locator(`[data-app="${id}"]`)

test('an administrator deletes the data of an uninstalled add-on and it leaves the list', async ({ page }) => {
  const { log } = await scene(page)
  await page.goto('/app/addons')
  await expect(row(page)).toContainText('Tables')
  await expect(row(page)).toContainText('12 KiB')
  if (shots) { await row(page).scrollIntoViewIfNeeded(); await page.screenshot({ path: `${shots}/retained-list.png` }) }
  await row(page).getByRole('button', { name: 'Delete the data of Tables…' }).click()

  const dialog = page.getByTestId('recovery-purge-dialog')
  await expect(dialog).toContainText('cannot be undone')
  await expect(dialog.getByTestId('scope-data')).toBeChecked()
  await expect(dialog.getByTestId('scope-backups')).not.toBeChecked()
  const confirm = page.getByRole('alertdialog').getByRole('button', { name: 'Purge' })
  await expect(confirm).toBeDisabled()
  await dialog.getByTestId('recovery-confirm-input').fill('Tables')
  await expect(confirm).toBeDisabled()
  await dialog.getByTestId('recovery-confirm-input').fill('tables')
  if (shots) await page.screenshot({ path: `${shots}/retained-dialog.png` })
  await confirm.click()

  await expect(page.getByTestId('recovery-notice')).toContainText('was purged')
  await expect(row(page)).toHaveCount(0)
  expect(log.purges).toHaveLength(1)
  expect(log.purges[0].id).toBe('tables')
  expect(log.purges[0].body).toEqual({ operationId: log.purges[0].confirm, confirm: 'tables', scope: { data: true, backups: false, recoveryCopies: false } })
})

test('backups that stay keep the add-on listed until they are purged too', async ({ page }) => {
  const { log } = await scene(page, { retained: [kept({ backups: 2, backupBytes: 2048, previousCopies: 1 })] })
  await page.goto('/app/addons')
  await expect(row(page)).toContainText('Backups: 2 (2 KiB)')
  await row(page).getByRole('button').click()
  await page.getByTestId('recovery-confirm-input').fill('tables')
  await page.getByRole('alertdialog').getByRole('button', { name: 'Purge' }).click()
  await expect(row(page)).toHaveAttribute('data-has-data', 'false')
  await expect(row(page)).toContainText('The data is deleted')
  // With no data left the dialog starts with what is there.
  await row(page).getByRole('button').click()
  await expect(page.getByTestId('scope-data')).not.toBeChecked()
  await expect(page.getByTestId('scope-backups')).toBeChecked()
  await expect(page.getByTestId('scope-copies')).toBeChecked()
  await page.getByTestId('recovery-confirm-input').fill('tables')
  await page.getByRole('alertdialog').getByRole('button', { name: 'Purge' }).click()
  await expect(page.getByTestId('retained-data').locator('[data-app]')).toHaveCount(0)
  expect(log.purges[1].body.scope).toEqual({ data: false, backups: true, recoveryCopies: true })
})

test('the list shows with no add-on installed, and a refusal is said and keeps the entry', async ({ page }) => {
  const { state } = await scene(page, { apps: [], installed: [] })
  state.purgeAnswer = { status: 409, json: { error: { type: 'busy', message: 'busy' } } }
  await page.goto('/app/addons')
  await row(page).getByRole('button').click()
  await page.getByTestId('recovery-confirm-input').fill('tables')
  await page.getByRole('alertdialog').getByRole('button', { name: 'Purge' }).click()
  await expect(page.getByTestId('recovery-notice')).toContainText('Another recovery operation')
  await expect(row(page)).toBeVisible()
})

test('a removal on the page brings the add-on into the list', async ({ page }) => {
  const { state } = await scene(page, { retained: [], apps: [app({ admin: { canStart: false, canStop: true, managementUrl: '/app/addons?manage=notes' } })], installed: [installedAddon()] })
  state.dispatch = (body) => {
    if (body.action !== 'uninstall') return null
    state.apps = []
    state.installed = []
    state.retained = [kept({ id: 'notes', title: 'Notes' })]
    return { json: { payload: { OperationID: body.operationId, AddonID: body.addonId, Phase: 'completed', Generation: 3 } } }
  }
  await page.goto('/app/addons')
  await expect(page.getByTestId('retained-data')).toHaveCount(0)
  await page.getByRole('button', { name: 'Actions for Notes' }).click()
  await page.getByRole('menuitem', { name: 'Remove' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove' }).click()
  await expect(row(page, 'notes')).toBeVisible()
})

test('a list that cannot be read says so and can be read again', async ({ page }) => {
  const { state } = await scene(page)
  state.retainedAnswer = { status: 503, json: { error: { type: 'addon_error', message: 'no' } } }
  await page.goto('/app/addons')
  const error = page.getByTestId('retained-error')
  await expect(error).toBeVisible()
  state.retainedAnswer = null
  await error.getByRole('button').click()
  await expect(row(page)).toBeVisible()
})

test('a person who is not an administrator sees nothing and asks for nothing', async ({ page }) => {
  const { log } = await scene(page, { user: MEMBER, permissions: { addons: true } })
  await page.goto('/app/addons')
  await expect(page.getByText('Notes').first()).toBeVisible()
  await expect(page.getByTestId('retained-data')).toHaveCount(0)
  expect(log.reads).toBe(0)
})
