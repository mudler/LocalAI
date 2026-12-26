import { test, expect } from './coverage-fixtures.js'
import {
  GB, NODE_ID, mockNodeStorage, storageView, modelsCategory, stagingCategory, stagedModels, nodePlan, run,
} from './node-storage-fixtures.js'

const models = (page) => page.getByTestId('node-storage-models')
const staging = (page) => page.getByTestId('node-storage-staging')
const dialog = (page) => page.getByTestId('storage-dialog')
const field = (page, category, key) => page.locator(`#node-storage-${category}-${key}`)
const confirm = (page) => page.getByTestId('storage-confirm')
const changes = (state) => state.sent.filter(s => s.method !== 'POST')
const realRuns = (state) => state.sent.filter(s => s.method === 'POST' && s.body.dry_run === false)

async function open(page, options) {
  const state = await mockNodeStorage(page, options)
  await page.goto(`/app/nodes/${NODE_ID}?tab=storage`)
  await expect(page.getByTestId('node-storage')).toBeVisible({ timeout: 15_000 })
  return state
}

// A worker that may not delete keeps every staged model and says so for each.
const blocked = (code, message) => storageView({
  categories: [modelsCategory({
    available: false, unavailable_reason: code, message, protected_count: 8,
    models: stagedModels().map(m => ({ ...m, reclaimable_bytes: 0, protected_reason: m.protected_reason || 'blocked' })),
  }), stagingCategory()],
})

test.describe('Worker storage tab', () => {
  test('is a tab beside Backends and shows use, sources, staged models and deletions', async ({ page }) => {
    await mockNodeStorage(page)
    await page.goto(`/app/nodes/${NODE_ID}`)
    const tabs = page.getByRole('tablist', { name: 'Node sections' }).getByRole('tab')
    await expect(tabs.nth(1)).toHaveText('Storage')
    await tabs.nth(1).click()
    await expect(page).toHaveURL(/tab=storage$/)

    await expect(models(page).locator('.ui-chip')).toHaveText('Over the limit')
    await expect(models(page).getByTestId('storage-facts')).toContainText('129.7 GB in 8 models, 5 protected')
    await expect(page.getByTestId('node-storage-source-models-max_size')).toHaveText('Set here')
    await expect(page.getByTestId('node-storage-source-models-min_free')).toHaveText('Worker environment')
    await expect(page.getByTestId('node-storage-source-models-ttl')).toHaveText('Default')
    await expect(field(page, 'models', 'max_size')).toHaveValue('110GB')
    const table = models(page).getByRole('table', { name: 'Staged models on this worker' })
    await expect(table.getByRole('row', { name: /juniper-reranker-v2/ })).toContainText('Pinned, or a warm failover target')
    await expect(table.getByRole('row', { name: /heron-vision/ })).toContainText('frees 9.8 GB')
    await expect(page.getByTestId('storage-events')).toContainText('cobalt-moe-8x7b')
    await expect(page.getByTestId('storage-events')).toContainText('Deletions on this worker', { ignoreCase: true })
  })

  test('says how much to free for the disk prompt cache, why, and sets the low mark of the node', async ({ page }) => {
    const prompt_cache = {
      reported: true, enabled: true, bytes: 0, files: 0, low_free_override_mib: 0, cluster_low_free_mib: 0, reclaim_on: true, reclaim_dry_run: false,
      status: { state: 'paused_low_disk', free_bytes: 30 * GB, total_bytes: 931 * GB, low_watermark_bytes: 50 * GB, shares_models_disk: true, reclaimed: { files: 0, short: true } },
    }
    const state = await open(page, { view: storageView({ prompt_cache }) })
    await expect(page.getByTestId('node-prompt-cache-action')).toContainText('Free 20 GB on this node to restart the disk prompt cache')
    await expect(page.getByTestId('node-prompt-cache-cause')).toContainText('found nothing of its own')
    await page.locator('#node-cache-low-free').fill('20480')
    await page.getByTestId('node-prompt-cache-save').click()
    await expect.poll(() => changes(state)).toEqual([{ method: 'PUT', body: { prompt_cache: { low_free_mib: 20480 } } }])
  })

  test('keeps the staged files limits folded while the category is off, and lets it be switched on', async ({ page }) => {
    const state = await open(page)
    await expect(staging(page).locator('.ui-chip')).toHaveText('Off')
    await expect(field(page, 'staging', 'enabled')).toHaveCount(0)
    await expect(staging(page).getByRole('button', { name: 'Reclaim now' })).toBeDisabled()
    const toggle = staging(page).getByRole('button', { name: 'Show limits' })
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await toggle.click()
    await expect(staging(page).getByRole('button', { name: 'Hide limits' })).toHaveAttribute('aria-expanded', 'true')
    await field(page, 'staging', 'enabled').check()
    // A draft keeps the limits open, and one save bar belongs to one category.
    await expect(staging(page).getByRole('button', { name: /limits$/ })).toHaveCount(0)
    await expect(page.getByTestId('node-storage-savebar-models')).toHaveCount(0)
    await page.getByTestId('node-storage-savebar-staging').getByRole('button', { name: 'Save for this worker' }).click()
    await expect.poll(() => changes(state)).toEqual([{ method: 'PUT', body: { staging: { enabled: true } } }])
    await expect(page.getByTestId('node-storage-savebar-staging')).toHaveCount(0)
  })

  test('saves only what was typed, and refuses what the server would', async ({ page }) => {
    const state = await open(page)
    const bar = page.getByTestId('node-storage-savebar-models')
    await field(page, 'models', 'ttl').fill('5m')
    await expect(page.getByTestId('node-storage-field-models-ttl')).toContainText('The shortest value is 1h')
    await expect(field(page, 'models', 'ttl')).toHaveAttribute('aria-invalid', 'true')
    await expect(bar.getByRole('button', { name: 'Save for this worker' })).toBeDisabled()
    await field(page, 'models', 'ttl').fill('30d')
    await field(page, 'models', 'max_size').fill('200GB')
    await expect(bar).toContainText('2 changes not saved. Preview and Reclaim now use the saved limits.')
    await expect(page.getByTestId('node-storage-field-models-max_size')).toContainText('200GB is 186.3 GB')
    await bar.getByRole('button', { name: 'Save for this worker' }).click()
    await expect.poll(() => changes(state)).toEqual([{ method: 'PUT', body: { models: { ttl: '30d', max_size: '200GB' } } }])
    await expect(bar).toHaveCount(0)
  })

  test('shows what the server said when it refuses a save, and keeps the draft', async ({ page }) => {
    const state = await open(page)
    state.settingsReply = { status: 400, json: { error: { message: 'invalid worker storage request: models max_size' } } }
    await field(page, 'models', 'max_size').fill('90GB')
    await page.getByTestId('node-storage-savebar-models').getByRole('button', { name: 'Save for this worker' }).click()
    await expect(page.getByTestId('node-storage-savebar-models')).toContainText('Not saved: invalid worker storage request')
    await expect(field(page, 'models', 'max_size')).toHaveValue('90GB')
    await page.getByTestId('node-storage-savebar-models').getByRole('button', { name: 'Discard' }).click()
    await expect(field(page, 'models', 'max_size')).toHaveValue('110GB')
  })

  test('removing an override applies at once, one field or the whole category', async ({ page }) => {
    const state = await open(page)
    await models(page).getByRole('button', { name: 'Use the worker’s value: Maximum size of staged models' }).click()
    await expect.poll(() => changes(state)).toEqual([{ method: 'PUT', body: { models: { max_size: null } } }])
    await models(page).getByRole('button', { name: 'Use the worker’s values for all' }).click()
    await expect.poll(() => changes(state)[1]).toEqual({ method: 'DELETE', category: 'models' })
  })

  test('a refresh does not overwrite what is being typed, and another tab does not lose it', async ({ page }) => {
    await page.clock.install()
    const state = await open(page)
    await field(page, 'models', 'max_size').fill('12')
    const reads = state.reads
    state.view = storageView({ categories: [modelsCategory({ settings: { ...modelsCategory().settings, max_size: { value: '500GB', source: 'override' } }, used_bytes: 10 * GB }), stagingCategory()] })
    await page.clock.runFor(16_000)
    await expect.poll(() => state.reads).toBeGreaterThan(reads)
    await expect(models(page).getByTestId('storage-facts')).toContainText('10 GB in 8 models')
    await expect(field(page, 'models', 'max_size')).toHaveValue('12')
    await page.getByRole('tab', { name: 'Logs' }).click()
    await page.getByRole('tab', { name: 'Storage' }).click()
    await expect(field(page, 'models', 'max_size')).toHaveValue('12')
    // Leaving the page asks first.
    await page.getByRole('link', { name: 'All workers' }).click()
    await expect(page.getByRole('alertdialog')).toBeVisible()
  })

  test('deletes only after the dry run and a confirm, and says why items are kept', async ({ page }) => {
    const state = await open(page)
    await models(page).getByRole('button', { name: 'Reclaim now' }).click()
    await expect(dialog(page)).toContainText('What reclaim would delete: staged models')
    await expect(page.getByTestId('storage-protected')).toContainText('Pinned, or a warm failover target')
    await expect(page.getByTestId('storage-protected')).toContainText('A backend process or a load on this worker holds it')
    await expect(page.getByTestId('storage-summary')).toContainText('54.3 GB')
    expect(state.sent).toEqual([{ method: 'POST', body: { category: 'models', dry_run: true } }])
    // Cancel holds the focus, so Enter never deletes.
    await expect(dialog(page).getByRole('button', { name: 'Cancel' })).toBeFocused()
    await confirm(page).click()
    await expect(page.getByTestId('storage-result')).toContainText('2 staged models deleted.')
    expect(realRuns(state)).toEqual([{ method: 'POST', body: { category: 'models', dry_run: false } }])
  })

  test('shows no reason for a worker that sends none', async ({ page }) => {
    const plan = nodePlan()
    await open(page, { dry: { json: run({ plan: { ...plan, protected: plan.protected.map(({ protected_reason: _r, ...rest }) => rest) } }) } })
    await models(page).getByRole('button', { name: 'Preview' }).click()
    const kept = page.getByTestId('storage-protected')
    await expect(kept).toContainText('juniper-reranker-v2')
    await expect(kept.locator('.stg-sub')).toHaveCount(0)
    await expect(kept.getByRole('columnheader', { name: 'Item', exact: true })).toBeVisible()
  })

  test('previews a category that is off without a delete button', async ({ page }) => {
    await open(page, { dry: { json: run({ reason: 'disabled', plan: nodePlan({ category: 'staging', enabled: false }) }) } })
    await staging(page).getByRole('button', { name: 'Preview' }).click()
    await expect(dialog(page)).toContainText('Reclaim of staged files is off here')
    await expect(confirm(page)).toHaveCount(0)
  })

  for (const [code, words] of [
    ['shared_directory', 'models directory is shared'],
    ['older_workers', 'runs an older version'],
    ['unverified', 'could not check whether'],
    ['frontend_unreachable', 'cannot reach the frontend'],
  ]) {
    test(`says why nothing is deleted (${code}) and offers no delete`, async ({ page }) => {
      await open(page, { view: blocked(code, 'what the server said'), dry: { json: run({ reason: code, message: 'what the server said', plan: nodePlan({ sufficient: false, shortfall_bytes: GB, evict: [], evict_total: 0 }) }) } })
      await expect(page.getByTestId('node-storage-block-models')).toContainText(words)
      await expect(page.getByTestId('node-storage-block-models')).toContainText('what the server said')
      await expect(models(page).getByRole('button', { name: 'Reclaim now' })).toBeDisabled()
      await models(page).getByRole('button', { name: 'Preview' }).click()
      await expect(page.getByTestId('storage-stopped')).toContainText(words)
      await expect(page.getByTestId('storage-short')).toHaveCount(0)
      await expect(confirm(page)).toHaveCount(0)
    })
  }

  test('offers no delete of staged files whose directory overlaps, although the plan lists some', async ({ page }) => {
    const view = storageView({ categories: [modelsCategory(), stagingCategory({ settings: { ...stagingCategory().settings, enabled: { value: true, source: 'override' } }, unavailable_reason: 'overlapping_directories', message: 'overlap' })] })
    await open(page, { view, dry: { json: run({ reason: 'overlapping_directories', message: 'overlap', plan: nodePlan({ category: 'staging' }) }) } })
    await staging(page).getByRole('button', { name: 'Preview' }).click()
    await expect(page.getByTestId('storage-stopped')).toContainText('overlaps a directory')
    await expect(confirm(page)).toHaveCount(0)
  })

  test('a run refused after the preview says that nothing was deleted', async ({ page }) => {
    await open(page, { real: { status: 409, json: { error: { type: 'storage_reclaim_blocked', reason: 'shared_directory', message: 'storage reclaim of models is not available on this node' } } } })
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await confirm(page).click()
    await expect(dialog(page)).toContainText('Nothing was deleted')
    await expect(page.getByTestId('storage-refused')).toContainText('models directory is shared')
    await expect(confirm(page)).toHaveCount(0)
  })

  test('says when the limits cannot be met, and takes the person to them', async ({ page }) => {
    await open(page, { real: { status: 507, json: { error: { type: 'storage_limit', category: 'models', limit_kind: 'max_size', limit: 40 * GB, shortfall_bytes: 5 * GB } } } })
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await confirm(page).click()
    await expect(page.getByTestId('storage-short')).toContainText('5 GB over the 40 GB size limit')
    await expect(confirm(page)).toHaveCount(0)
    await dialog(page).getByRole('button', { name: 'Change limits' }).click()
    await expect(field(page, 'models', 'max_size')).toBeFocused()
  })

  for (const [name, reply, words] of [
    ['switched off meanwhile (409)', { status: 409, json: { error: { type: 'storage_reclaim_disabled', message: 'off' } } }, 'is off now. Nothing was deleted.'],
    ['not allowed (403)', { status: 403, json: { error: { message: 'forbidden' } } }, 'You are not allowed'],
    ['node removed (404)', { status: 404, json: { error: { message: 'node not found' } } }, 'does not reclaim this category'],
    ['no answer', { json: { node_id: NODE_ID, supported: true, reachable: false, reason: 'unreachable', message: 'timeout' } }, 'may or may not have deleted'],
    ['server error', { status: 500, json: { error: { message: 'boom' } } }, 'could not be completed'],
  ]) {
    test(`reports a run that failed: ${name}`, async ({ page }) => {
      await open(page, { real: reply })
      await models(page).getByRole('button', { name: 'Preview' }).click()
      await confirm(page).click()
      await expect(dialog(page)).toContainText(words)
      await expect(confirm(page)).toHaveCount(0)
    })
  }

  test('an offline worker shows what is set here, which can be removed and not edited', async ({ page }) => {
    const view = storageView({
      reachable: false, reason: 'unreachable', message: 'the node is offline', categories: [], recent_events: [],
      override: { revision: 4, models: { max_size: '110GB' }, staging: { enabled: true, ttl: '2h' } },
    })
    const state = await open(page, { view, node: { status: 'offline' } })
    await expect(page.getByTestId('node-storage-offline')).toContainText('This worker did not answer.')
    await expect(page.getByTestId('node-storage-offline')).toContainText('the node is offline')
    const panel = page.getByRole('tabpanel')
    await expect(panel.getByRole('textbox')).toHaveCount(0)
    await expect(panel.getByRole('checkbox')).toHaveCount(0)
    await expect(panel.getByRole('button', { name: /Reclaim|Preview|Save/ })).toHaveCount(0)
    await expect(panel.getByRole('row', { name: /Delete old staged files/ })).toContainText('On')
    await panel.getByRole('button', { name: 'Remove: Delete staged files after, Staged files' }).click()
    await expect.poll(() => changes(state)).toEqual([{ method: 'PUT', body: { staging: { ttl: null } } }])
  })

  test('takes the delete button away when the worker goes offline with the preview open', async ({ page }) => {
    await page.clock.install()
    const state = await open(page)
    await models(page).getByRole('button', { name: 'Preview' }).click()
    await expect(confirm(page)).toBeVisible()
    state.view = storageView({ reachable: false, reason: 'unreachable', message: 'the node is offline', categories: [] })
    await page.clock.runFor(16_000)
    await expect(page.getByTestId('storage-stopped')).toContainText('This worker did not answer.')
    await expect(confirm(page)).toHaveCount(0)
    await dialog(page).getByRole('button', { name: 'Close' }).last().click()
    await expect(page.getByTestId('node-storage-offline')).toBeVisible()
  })

  for (const [reason, words] of [['older_worker', 'without storage reclaim control'], ['pending', 'not approved yet']]) {
    test(`says why there is nothing to control (${reason})`, async ({ page }) => {
      await open(page, { view: storageView({ supported: false, reachable: false, reason, categories: [], recent_events: [] }) })
      await expect(page.getByTestId('node-storage-unsupported')).toContainText(words)
      await expect(page.getByRole('tabpanel').getByRole('button', { name: /Reclaim|Preview/ })).toHaveCount(0)
    })
  }

  test('says when nothing is staged and when a category cannot be read', async ({ page }) => {
    await open(page, { view: storageView({ categories: [
      modelsCategory({ models: [], models_total: 0, used_bytes: 0, item_count: 0, protected_count: 0 }),
      stagingCategory({ error: 'reading "staging": permission denied' }),
    ], recent_events: [] }) })
    await expect(page.getByTestId('node-storage-empty')).toContainText('Nothing is staged here.')
    await expect(staging(page)).toContainText('Staged files could not be read.')
    await expect(staging(page).getByRole('button', { name: 'Preview' })).toHaveCount(0)
  })

  test('a failed read says so, retries, and keeps what it had when a later one fails', async ({ page }) => {
    await page.clock.install()
    const state = await mockNodeStorage(page, { view: { status: 403, json: { error: { message: 'forbidden' } } } })
    await page.goto(`/app/nodes/${NODE_ID}?tab=storage`)
    await expect(page.getByText('You are not allowed to see this worker’s storage.')).toBeVisible({ timeout: 15_000 })
    state.view = storageView()
    await page.getByRole('button', { name: /Retry|Try again/ }).click()
    await expect(models(page)).toBeVisible()
    state.view = { status: 500, json: { error: { message: 'boom' } } }
    await page.clock.runFor(16_000)
    await expect(page.getByTestId('node-storage-stale')).toContainText('This shows what was read before.')
    await expect(models(page)).toBeVisible()
  })

  test('an agent worker has no Storage tab', async ({ page }) => {
    await mockNodeStorage(page, { node: { node_type: 'agent' } })
    await page.goto(`/app/nodes/${NODE_ID}?tab=storage`)
    await expect(page.getByRole('heading', { name: 'alpha' })).toBeVisible({ timeout: 15_000 })
    await expect(page.getByRole('tab', { name: 'Storage' })).toHaveCount(0)
  })

  for (const theme of ['light', 'dark']) {
    test(`fits a phone without horizontal scroll (${theme})`, async ({ page }) => {
      await page.setViewportSize({ width: 390, height: 800 })
      await page.addInitScript(t => localStorage.setItem('localai-theme', t), theme)
      await open(page)
      await field(page, 'models', 'max_size').fill('90GB')
      const overflow = () => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(await overflow()).toBeLessThanOrEqual(0)
      await models(page).getByRole('button', { name: 'Preview' }).click()
      await expect(confirm(page)).toBeVisible()
      expect(await overflow()).toBeLessThanOrEqual(0)
    })
  }

  test('calls no staged model deletable while reclaim is off', async ({ page }) => {
    // With the category off the worker gives a free model no reason of its own.
    const off = modelsCategory({ available: false, unavailable_reason: 'disabled', settings: { ...modelsCategory().settings, enabled: { value: false, source: 'override' } } })
    await open(page, { view: storageView({ categories: [off, stagingCategory()] }) })
    const table = models(page).getByRole('table', { name: 'Staged models on this worker' })
    await expect(table.getByRole('row', { name: /driftwood/ })).toContainText('Reclaim is off')
    await expect(table.getByRole('row', { name: /juniper/ })).toContainText('Pinned')
    await expect(table).not.toContainText('Can be deleted')
    await expect(table).not.toContainText('frees ')
  })

  test('offers no preview while a save is on its way', async ({ page }) => {
    const state = await open(page)
    let release
    const held = new Promise(resolve => { release = resolve })
    await page.route(new RegExp(`/api/nodes/${NODE_ID}/reclaim/settings`), async r => {
      await held
      await r.fulfill({ json: state.view })
    })
    await field(page, 'models', 'max_size').fill('50GB')
    await page.getByTestId('node-storage-savebar-models').getByRole('button', { name: 'Save for this worker' }).click()
    await expect(models(page).getByRole('button', { name: 'Preview' })).toBeDisabled()
    await expect(models(page).getByRole('button', { name: 'Reclaim now' })).toBeDisabled()
    release()
    await expect(models(page).getByRole('button', { name: 'Preview' })).toBeEnabled()
  })

  test('has no Storage tab outside distributed mode', async ({ page }) => {
    await page.route('**/api/features', r => r.fulfill({ json: { distributed: false } }))
    await page.route(`**/api/nodes/${NODE_ID}`, r => r.fulfill({ status: 503, json: { error: 'distributed mode not enabled' } }))
    await page.goto(`/app/nodes/${NODE_ID}?tab=storage`)
    await expect(page.getByTestId('node-error')).toBeVisible({ timeout: 15_000 })
    await expect(page.getByRole('tab')).toHaveCount(0)
    await expect(page.getByTestId('node-storage')).toHaveCount(0)
  })
})
