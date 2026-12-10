import { test, expect } from './coverage-fixtures.js'
import { mockSettings } from './settings-fixtures.js'
import { STORAGE_SETTINGS, mockStorage, statusFixture, planFixture, category } from './storage-fixtures.js'

const row = (page, key) => page.locator(`[data-field="${key}"]`)
const models = (page) => page.getByTestId('storage-models')
const dialog = (page) => page.getByTestId('storage-dialog')
const pending = (page) => page.getByTestId('settings-pending')

async function open(page, { settings = STORAGE_SETTINGS, ...storage } = {}) {
  const saved = await mockSettings(page, settings)
  const store = await mockStorage(page, storage)
  await page.goto('/app/settings?group=storage')
  await expect(page.getByTestId('storage-group')).toBeVisible()
  return { saved, store }
}

test.describe('Settings: Storage', () => {
  test('off: says nothing is deleted and keeps the limits disabled', async ({ page }) => {
    await open(page, {
      settings: { ...STORAGE_SETTINGS, reclaim_models_enabled: false, reclaim_outputs_enabled: false, reclaim_models_max_size: '' },
      status: statusFixture({ enabled: false }),
    })
    await expect(page.locator('.st-group[aria-current="true"]')).toHaveText(/Storage/)
    await expect(page.getByTestId('storage-all-off')).toContainText('Reclaim is off. Nothing is deleted.')
    await expect(models(page)).toContainText('Off')
    await expect(models(page).getByTestId('storage-facts')).toContainText('nothing is deleted while this is off')
    await expect(models(page).getByRole('button', { name: 'Reclaim now' })).toBeDisabled()
    await expect(models(page).getByRole('button', { name: 'Preview' })).toBeEnabled()
    await expect(row(page, 'reclaim_models_max_size').locator('input')).toBeDisabled()
    await expect(page.getByTestId('storage-events')).toHaveCount(0)
    // A frontend has no staged files and one policy: neither is offered.
    await expect(page.locator('[data-field^="reclaim_staging"], [data-field$="_policy"]')).toHaveCount(0)
    await expect(page.getByTestId('storage-group')).toContainText('Staged files exist only on distributed workers')
  })

  test('on: shows use, the conversion of a typed size and the deletions', async ({ page }) => {
    await open(page, { status: statusFixture() })
    await expect(models(page)).toContainText('On')
    await expect(models(page).getByTestId('storage-facts')).toContainText('120 GB')
    await expect(models(page).getByTestId('storage-facts')).toContainText('in 16 models, 2 protected · limit 279 GB')
    await expect(page.getByTestId('storage-outputs').getByTestId('storage-facts')).toContainText('files older than 7 days are deleted')
    await expect(page.getByTestId('st-extra-reclaim_models_max_size')).toHaveText('300GB is 279.4 GB as this page counts it.')
    await row(page, 'reclaim_models_max_size').locator('input').fill('500GiB')
    await expect(page.getByTestId('st-extra-reclaim_models_max_size')).toHaveCount(0)
    await expect(page.getByTestId('storage-events')).toContainText('phi-4-mini-instruct')
    await expect(page.getByTestId('storage-events')).toContainText('Size limit')
  })

  test('over the limit is said on the category', async ({ page }) => {
    await open(page)
    await expect(models(page).locator('.ui-chip')).toHaveText('Over the limit')
    await expect(page.getByTestId('storage-outputs').locator('.ui-chip')).toHaveText('On')
  })

  test('applying a change sends only it and reads the storage again', async ({ page }) => {
    const { saved, store } = await open(page)
    store.status = statusFixture()
    await row(page, 'reclaim_outputs_ttl').locator('input').fill('3d')
    await expect(pending(page)).toContainText('Preview and Reclaim now use the applied limits.')
    await pending(page).getByRole('button', { name: 'Apply' }).click()
    await expect(pending(page)).toHaveCount(0)
    expect(saved.posts).toEqual([{ reclaim_outputs_ttl: '3d' }])
    await expect(models(page).locator('.ui-chip')).toHaveText('On')
  })

  test('a value the server would refuse blocks Apply and says why by the field', async ({ page }) => {
    await open(page)
    await row(page, 'reclaim_outputs_ttl').locator('input').fill('5m')
    await expect(row(page, 'reclaim_outputs_ttl').getByRole('alert')).toHaveText('The shortest value is 1h. Write 0 to switch it off.')
    await expect(pending(page).getByRole('button', { name: 'Apply' })).toBeDisabled()
  })

  test('a 400 of the server shows by the field and in the Apply bar', async ({ page }) => {
    const { saved } = await open(page)
    const message = 'Invalid storage reclaim setting: models max_size: invalid size "9GB"'
    saved.failNext = message
    await row(page, 'reclaim_models_max_size').locator('input').fill('9GB')
    await pending(page).getByRole('button', { name: 'Apply' }).click()
    await expect(page.getByTestId('settings-pending-error')).toHaveText(message)
    await expect(row(page, 'reclaim_models_max_size').getByRole('alert')).toHaveText(message)
    await row(page, 'reclaim_models_max_size').locator('input').fill('90GB')
    await expect(page.getByTestId('settings-pending-error')).toHaveCount(0)
  })

  test('Preview is a dry run and Cancel deletes nothing', async ({ page }) => {
    const { store } = await open(page)
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await expect(dialog(page)).toContainText('What reclaim would delete: models')
    await expect(dialog(page).getByTestId('storage-summary')).toContainText('44.8 GB')
    await expect(dialog(page)).toContainText('mistral-small-3.2-24b-instruct')
    await expect(dialog(page).getByTestId('storage-protected')).toContainText('qwen3-32b-instruct')
    await expect(dialog(page).getByRole('button', { name: 'Cancel' })).toBeFocused()
    await dialog(page).getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog(page)).toHaveCount(0)
    expect(store.requests).toEqual([{ category: 'models', dry_run: true }])
  })

  test('Reclaim now sends dry_run false only after the confirm button', async ({ page }) => {
    const { store } = await open(page)
    await models(page).getByRole('button', { name: 'Reclaim now' }).click()
    const confirm = dialog(page).getByRole('button', { name: 'Delete 3 models' })
    await expect(confirm).toBeVisible()
    expect(store.requests).toEqual([{ category: 'models', dry_run: true }])
    await confirm.click()
    await expect(dialog(page)).toContainText('Reclaim finished')
    await expect(dialog(page).getByTestId('storage-result')).toHaveText(/2 models deleted\. 1 came into use and was skipped\./)
    await expect(dialog(page).getByTestId('storage-skipped')).toContainText('flux.1-schnell')
    expect(store.requests).toEqual([{ category: 'models', dry_run: true }, { category: 'models', dry_run: false }])
    await expect(dialog(page).getByRole('button', { name: 'Done' })).toBeFocused()
    await dialog(page).getByRole('button', { name: 'Done' }).click()
    await expect(dialog(page)).toHaveCount(0)
  })

  test('a 507 says the limit cannot be met and that nothing was deleted', async ({ page }) => {
    await open(page, {
      reply: {
        status: 507,
        json: { error: { type: 'storage_limit', message: 'x', category: 'models', needed: 0, limit: 279 * 1024 ** 3, limit_kind: 'max_size', shortfall_bytes: 11 * 1024 ** 3 } },
      },
    })
    await models(page).getByRole('button', { name: 'Reclaim now' }).click()
    await dialog(page).getByRole('button', { name: 'Delete 3 models' }).click()
    await expect(dialog(page)).toContainText('Reclaim cannot meet the limit')
    await expect(dialog(page).getByTestId('storage-short')).toContainText('would still leave 11 GB over the 279 GB size limit')
    await expect(dialog(page).getByTestId('storage-confirm')).toHaveCount(0)
  })

  test('an insufficient plan offers no delete', async ({ page }) => {
    await open(page, { plan: planFixture({ sufficient: false, shortfall_bytes: 11 * 1024 ** 3, evict: [], evict_total: 0, bytes_freed: 0 }) })
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await expect(dialog(page).getByTestId('storage-short')).toContainText('still leave you 11 GB short. Unpin or stop a model')
    await expect(dialog(page).getByTestId('storage-confirm')).toHaveCount(0)
  })

  test('a preview of a category that is off leads to its switch', async ({ page }) => {
    await open(page, {
      settings: { ...STORAGE_SETTINGS, reclaim_models_enabled: false },
      status: statusFixture({ enabled: false }), plan: planFixture({ enabled: false }),
    })
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await expect(dialog(page)).toContainText('Reclaim of models is off.')
    await expect(dialog(page).getByTestId('storage-confirm')).toHaveCount(0)
    await dialog(page).getByRole('button', { name: 'Switch on in Settings' }).click()
    await expect(row(page, 'reclaim_models_enabled').getByRole('switch')).toBeFocused()
  })

  test('a category that cannot be read says why and keeps its settings', async ({ page }) => {
    const status = statusFixture()
    status.categories[1] = category('outputs', { error: 'read disk space: input/output error' })
    await open(page, { status })
    const outputs = page.getByTestId('storage-outputs')
    await expect(outputs).toContainText('Generated files could not be read.')
    await expect(outputs).toContainText('input/output error')
    await expect(outputs.getByRole('button', { name: 'Preview' })).toHaveCount(0)
    await expect(row(page, 'reclaim_outputs_ttl')).toBeVisible()
  })

  test('distributed: models are unavailable and workers are guidance only', async ({ page }) => {
    const status = statusFixture()
    status.categories[0] = category('models', { available: false })
    await open(page, { status, distributed: true })
    await expect(models(page)).toContainText('Not available')
    await expect(models(page)).toContainText('Deleting a model here also removes it from the workers.')
    await expect(models(page).getByRole('link', { name: 'Workers' })).toHaveAttribute('href', /\/app\/nodes$/)
    await expect(page.locator('[data-field^="reclaim_models"]')).toHaveCount(0)
    await expect(row(page, 'reclaim_outputs_enabled')).toBeVisible()
    const workers = page.getByTestId('storage-workers')
    await expect(workers).toContainText('Workers reclaim their staged model copies by default.')
    await expect(workers).toContainText('--reclaim-models-enabled=false')
    await expect(workers).toContainText('without a restart, through the admin API or the LocalAI Assistant')
    await expect(workers.locator('input, [role="switch"]')).toHaveCount(0)
    await page.getByRole('searchbox').fill('reclaim_models')
    await expect(page.getByTestId('settings-results-title')).toHaveText('No settings found')
  })

  test('search finds the storage settings and says they are in Storage', async ({ page }) => {
    await open(page)
    await page.getByRole('searchbox').fill('generated files after')
    await expect(row(page, 'reclaim_outputs_ttl')).toContainText('Storage')
  })
})
