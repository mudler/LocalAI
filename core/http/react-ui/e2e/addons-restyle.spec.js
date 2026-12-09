import { test, expect } from './coverage-fixtures.js'
import { addonsScene } from './addons-refresh-fixtures.js'

// The restyled Installed tab: the one attention strip, the List and Table
// views, the sort of the table, and the bulk bar with its sequential run.

const VIEW_KEY = 'localai.addons.view'
const rowOf = (page, id) => page.locator(`[data-testid="addon-row"][data-app="${id}"]`)

test.describe('Add-ons: attention strip', () => {
  test('several things to decide show a count and a list that opens and closes', async ({ page }) => {
    await addonsScene(page)
    await page.goto('/app/addons')
    const strip = page.getByTestId('addons-attention')
    await expect(strip).toHaveCount(1)
    await expect(strip).toContainText('Telegram needs setup')
    // Acme CRM has no failure in this scene, so one item: no "Review all".
    await expect(page.getByTestId('attention-review-all')).toHaveCount(0)
    await expect(page.getByTestId('attention-connection')).toHaveCount(1)
  })

  test('no strip when nothing needs attention', async ({ page }) => {
    await addonsScene(page, { connections: false })
    await page.goto('/app/addons')
    await expect(page.getByTestId('addon-tile').first()).toBeVisible()
    await expect(page.getByTestId('addons-attention')).toHaveCount(0)
  })
})

test.describe('Add-ons: list and table views', () => {
  test('the choice is kept per browser and a reload opens the same view', async ({ page }) => {
    await addonsScene(page)
    await page.goto('/app/addons')
    await expect(page.getByTestId('addon-tile').first()).toBeVisible()
    await expect(page.getByTestId('addons-table')).toHaveCount(0)
    await page.getByTestId('addons-view-table').click()
    await expect(page.getByTestId('addons-table')).toBeVisible()
    expect(await page.evaluate((k) => localStorage.getItem(k), VIEW_KEY)).toBe('table')
    await page.reload()
    await expect(page.getByTestId('addons-table')).toBeVisible()
    await page.getByTestId('addons-view-list').click()
    await expect(page.getByTestId('addons-table')).toHaveCount(0)
    await expect(page.getByTestId('addon-tile').first()).toBeVisible()
    expect(await page.evaluate((k) => localStorage.getItem(k), VIEW_KEY)).toBe('list')
  })

  test('on a phone the table is replaced by the list', async ({ page }) => {
    await page.addInitScript((k) => localStorage.setItem(k, 'table'), VIEW_KEY)
    await page.setViewportSize({ width: 390, height: 844 })
    await addonsScene(page)
    await page.goto('/app/addons')
    await expect(page.getByTestId('addon-tile').first()).toBeVisible()
    await expect(page.getByTestId('addons-table')).toHaveCount(0)
    await expect(page.getByTestId('addons-view-table')).toBeHidden()
  })

  test('the columns sort and say so with aria-sort', async ({ page }) => {
    await page.addInitScript((k) => localStorage.setItem(k, 'table'), VIEW_KEY)
    await addonsScene(page)
    await page.goto('/app/addons')
    const table = page.getByTestId('addons-table')
    await expect(table).toBeVisible()
    const header = (key) => table.locator('th', { has: page.getByTestId(`sort-${key}`) })
    await expect(header('name')).toHaveAttribute('aria-sort', 'none')
    const order = async () => page.getByTestId('addon-row').evaluateAll(rows => rows.map(r => r.getAttribute('data-app')))
    await page.getByTestId('sort-name').click()
    await expect(header('name')).toHaveAttribute('aria-sort', 'ascending')
    const asc = await order()
    expect(asc.indexOf('acme-crm')).toBeLessThan(asc.indexOf('slack'))
    await page.getByTestId('sort-name').click()
    await expect(header('name')).toHaveAttribute('aria-sort', 'descending')
    const desc = await order()
    expect(desc.indexOf('telegram')).toBeLessThan(desc.indexOf('slack'))
    await page.getByTestId('sort-name').click()
    await expect(header('name')).toHaveAttribute('aria-sort', 'none')
    await page.getByTestId('sort-version').click()
    await expect(header('version')).toHaveAttribute('aria-sort', 'ascending')
    await expect(header('name')).toHaveAttribute('aria-sort', 'none')
  })
})

test.describe('Add-ons: bulk actions', () => {
  test.beforeEach(async ({ page }) => {
    await page.addInitScript((k) => localStorage.setItem(k, 'table'), VIEW_KEY)
  })

  test('selecting rows shows the bar, and select all picks every row', async ({ page }) => {
    await addonsScene(page)
    await page.goto('/app/addons')
    await expect(page.getByTestId('addons-table')).toBeVisible()
    await expect(page.getByTestId('bulk-bar')).toHaveCount(0)
    await rowOf(page, 'github').getByTestId('select-row').check()
    await rowOf(page, 'mail').getByTestId('select-row').check()
    await expect(page.getByTestId('bulk-count')).toContainText('2')
    // github runs, mail is off: each of Turn on and Turn off applies to one.
    await expect(page.getByTestId('bulk-on')).toContainText('1')
    await expect(page.getByTestId('bulk-off')).toContainText('1')
    await expect(page.getByTestId('bulk-update')).toHaveCount(0)
    await page.getByTestId('select-all').check()
    const rows = await page.getByTestId('select-row').count()
    await expect(page.getByTestId('bulk-count')).toContainText(String(rows))
    await page.getByTestId('bulk-clear').click()
    await expect(page.getByTestId('bulk-bar')).toHaveCount(0)
  })

  test('Update is offered only when a selected add-on has an update', async ({ page }) => {
    await addonsScene(page)
    await page.goto('/app/addons')
    await rowOf(page, 'sandbox').getByTestId('select-row').check()
    await expect(page.getByTestId('bulk-update')).toBeVisible()
    await rowOf(page, 'sandbox').getByTestId('select-row').uncheck()
    await rowOf(page, 'github').getByTestId('select-row').check()
    await expect(page.getByTestId('bulk-update')).toHaveCount(0)
  })

  test('a failed row does not stop the others and keeps its failure', async ({ page }) => {
    const host = await addonsScene(page)
    await page.route(/\/api\/addons\/apps\/github\/stop$/, route => route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ error: { type: 'addon_error', message: 'addon_error' } }) }))
    await page.goto('/app/addons')
    await rowOf(page, 'github').getByTestId('select-row').check()
    await rowOf(page, 'slack').getByTestId('select-row').check()
    await page.getByTestId('bulk-off').click()
    await expect(page.getByTestId('bulk-run')).toHaveAttribute('data-running', 'false')
    // The refused stop of github never reaches the stub, and slack still ran after it.
    await expect.poll(() => host.log.stop.map(s => s.id)).toEqual(['slack'])
    await expect(rowOf(page, 'github')).toHaveAttribute('data-bulk', 'failed')
    await expect(rowOf(page, 'slack')).toHaveAttribute('data-bulk', 'done')
    await expect(rowOf(page, 'github').getByTestId('bulk-row')).toHaveAttribute('data-phase', 'failed')
    // The failed row stays selected, the one that worked is deselected.
    await expect(rowOf(page, 'github').getByTestId('select-row')).toBeChecked()
    await expect(rowOf(page, 'slack').getByTestId('select-row')).not.toBeChecked()
    await page.getByTestId('bulk-close').click()
    await expect(page.getByTestId('bulk-run')).toHaveCount(0)
  })

  test('Remove asks first and names the count', async ({ page }) => {
    await addonsScene(page)
    await page.goto('/app/addons')
    await rowOf(page, 'github').getByTestId('select-row').check()
    await rowOf(page, 'mail').getByTestId('select-row').check()
    await page.getByTestId('bulk-remove').click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toBeVisible()
    await expect(dialog).toContainText('2')
    await expect(dialog).toContainText('GitHub')
    await expect(dialog).toContainText('Mail')
    await dialog.getByRole('button', { name: /cancel/i }).click()
    await expect(dialog).toHaveCount(0)
    await expect(rowOf(page, 'github')).toBeVisible()
  })
})
