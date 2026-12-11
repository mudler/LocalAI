import { test, expect } from './coverage-fixtures.js'
import { mockLedger, openFilters } from './ledger-fixtures.js'
import { mockReclaim, failedLimit, SIZED_GALLERY, LIMIT, DUE } from './reclaim-fixtures.js'

// Storage reclaim on the models pages. Every answer is the server's dry run,
// mocked here; the page only shows it.

const rows = (page) => page.locator('[data-testid="installed-models-rail-item"]')
const row = (page, name) => page.locator(`[data-entity="${name}"]`)
const pane = (page) => page.locator('[data-testid="installed-models-pane"]')
const discover = (page) => page.locator('[data-testid="discover-pane"]')

async function installed(page, options = {}, url = '/app/models?view=installed') {
  const state = await mockLedger(page)
  const requests = await mockReclaim(page, options)
  await page.goto(url)
  await expect(rows(page).first()).toBeVisible({ timeout: 15_000 })
  return { state, requests }
}

async function explore(page, { reclaim = {}, ledger = {} } = {}, url = '/app/models') {
  const state = await mockLedger(page, { gallery: SIZED_GALLERY, ...ledger })
  const requests = await mockReclaim(page, reclaim)
  await page.goto(url)
  await expect(page.locator('[data-testid="discover-rail-item"]').first()).toBeVisible({ timeout: 15_000 })
  return { state, requests }
}

const installPlans = (requests) => requests.filter(r => r.incoming_bytes)

test.describe('Reclaim - installed models', () => {
  test('shows last use, the removal order and what is protected', async ({ page }) => {
    const { requests } = await installed(page)
    await expect(page.getByRole('columnheader', { name: 'Last used' })).toBeVisible()
    await expect(row(page, 'llama-3.3-70b-instruct-iq2').getByTestId('row-used')).toContainText('62 days ago')
    await expect(row(page, 'llama-3.3-70b-instruct-iq2').getByTestId('row-used')).toContainText('Due · #1')
    await expect(row(page, 'flux.1-schnell').getByTestId('row-used')).toContainText('Removal #3')
    await expect(row(page, 'qwen3-8b-instruct').getByTestId('row-used')).toContainText('Protected')
    expect(requests[0]).toEqual({ category: 'models', dry_run: true, include_items: true })
  })

  test('At risk lists what the next check removes', async ({ page }) => {
    await installed(page)
    await openFilters(page)
    const tab = page.getByTestId('ledger-states').getByRole('button', { name: /^At risk/ })
    await expect(tab).toContainText(String(DUE.length))
    await tab.click()
    await expect(page).toHaveURL(/[?&]state=atrisk/)
    await expect(rows(page)).toHaveCount(DUE.length)
  })

  test('At risk with nothing due says what the order means', async ({ page }) => {
    await mockLedger(page)
    await mockReclaim(page, { due: [] })
    await page.goto('/app/models?view=installed&state=atrisk')
    await expect(page.getByTestId('installed-models')).toContainText('No model is due for removal')
  })

  test('sorting by last used puts the oldest first', async ({ page }) => {
    await installed(page)
    await page.getByRole('button', { name: 'Last used' }).click()
    await expect(rows(page).first()).toHaveAttribute('data-entity', 'llama-3.3-70b-instruct-iq2')
  })

  test('the detail panel says when a model was used and where it stands', async ({ page }) => {
    await installed(page)
    await row(page, 'flux.1-schnell').click()
    await expect(pane(page).getByTestId('detail-last-used')).toContainText('33 days ago')
    await expect(pane(page).getByTestId('detail-reclaim')).toContainText('Number 3 in the removal order')
  })

  test('a pinned model reads as protected', async ({ page }) => {
    await installed(page)
    await row(page, 'qwen3-8b-instruct').click()
    await expect(pane(page).getByTestId('detail-reclaim')).toHaveText('Protected: pinned.')
  })

  test('the model page of an installed model says the same', async ({ page }) => {
    await installed(page)
    await row(page, 'flux.1-schnell').locator('[data-row-open]').click()
    await expect(page.getByTestId('overview-last-used')).toContainText('33 days ago')
    await expect(page.getByTestId('overview-reclaim')).toContainText('Number 3 in the removal order')
  })

  test('with reclaim off there are no marks and no At risk filter', async ({ page }) => {
    await installed(page, { enabled: false }, '/app/models?view=installed&state=atrisk')
    // The filter in the link does not apply, so every model is listed.
    await expect(rows(page)).toHaveCount(13)
    await expect(page.getByRole('columnheader', { name: 'Last used' })).toBeVisible()
    await expect(page.getByText(/Removal #|Due ·/)).toHaveCount(0)
    await openFilters(page)
    await expect(page.getByTestId('ledger-states').getByRole('button', { name: /^At risk/ })).toHaveCount(0)
  })

  test('a server that does not reclaim models adds nothing to the page', async ({ page }) => {
    await installed(page, { unavailable: true })
    await expect(page.getByRole('columnheader', { name: 'Last used' })).toHaveCount(0)
    await expect(page.getByTestId('row-used')).toHaveCount(0)
    await openFilters(page)
    await expect(page.getByTestId('ledger-states').getByRole('button', { name: /^At risk/ })).toHaveCount(0)
  })

  test('on a phone the last use sits under the name', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await installed(page)
    await expect(row(page, 'flux.1-schnell').getByTestId('row-used-phone')).toContainText('Removal #3')
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  })
})

test.describe('Reclaim - before an install', () => {
  test('the pane names the models an install would remove', async ({ page }) => {
    const { state, requests } = await explore(page, {}, '/app/models?model=qwen3-32b-instruct')
    const headsUp = discover(page).getByTestId('install-heads-up')
    await expect(headsUp).toContainText('Installing this removes 4 models')
    await expect(headsUp).toContainText('llama-3.3-70b-instruct-iq2')
    await expect(headsUp).toContainText('1 more')
    const size = SIZED_GALLERY.find(e => e.name === 'qwen3-32b-instruct').estimate.sizeBytes
    expect(installPlans(requests)[0]).toEqual({ category: 'models', dry_run: true, incoming_bytes: size })
    // The heads-up is on screen, so the button installs without asking again.
    await discover(page).getByTestId('discover-install').click()
    await expect.poll(() => state.installs.length).toBe(1)
    await expect(page.getByTestId('install-guard')).toHaveCount(0)
  })

  test('the pane says when an install cannot succeed', async ({ page }) => {
    await explore(page, { reclaim: { plan: 'cannot' } }, '/app/models?model=qwen3-32b-instruct')
    const error = discover(page).getByTestId('install-cannot-fit')
    await expect(error).toContainText('This install cannot succeed')
    await expect(error).toContainText('Category: models.')
    await expect(error).toContainText('Space needed: 19.2 GB')
    // 19.2 is under 20, so the box says what else is in the way.
    await expect(error.getByTestId('storage-limit-why')).toContainText('What cannot be removed')
    await expect(error.getByTestId('storage-limit-why')).toContainText('already takes 16 GB of the 20 GB size limit')
    await expect(error).toContainText('unpin or remove models')
  })

  test('a download larger than the limit says so, and does not suggest unpinning', async ({ page }) => {
    await explore(page, { reclaim: { plan: 'too_large' } }, '/app/models?model=qwen3-32b-instruct')
    const error = discover(page).getByTestId('install-cannot-fit')
    await expect(error.getByTestId('storage-limit-why')).toHaveText('The download alone is larger than the size limit of 12 GB.')
    await expect(error).toContainText('choose a smaller model')
    await expect(error).not.toContainText('unpin')
  })

  test('a free-space floor names the floor and what is missing', async ({ page }) => {
    await explore(page, { reclaim: { plan: 'min_free' } }, '/app/models?model=qwen3-32b-instruct')
    const why = discover(page).getByTestId('install-cannot-fit').getByTestId('storage-limit-why')
    await expect(why).toContainText('80 GB of the disk must stay free')
    await expect(why).toContainText('37.2 GB would still be missing')
  })

  test('a size the server does not know says nothing', async ({ page }) => {
    // No sizeSource: the estimate is not the sum of the files.
    const { requests } = await explore(page, { ledger: { gallery: undefined } }, '/app/models?model=qwen3-32b-instruct')
    await expect(discover(page).getByTestId('discover-install')).toBeVisible()
    // The estimate has answered once the pane states the size.
    await expect(discover(page)).toContainText('GB')
    await page.waitForTimeout(1000)
    await expect(page.getByTestId('install-heads-up')).toHaveCount(0)
    expect(installPlans(requests)).toHaveLength(0)
  })

  test('a row install asks first, and Cancel installs nothing', async ({ page }) => {
    const { state } = await explore(page)
    const button = row(page, 'qwen3-30b-a3b').getByTestId('discover-row-install')
    await button.click()
    const dialog = page.getByTestId('install-guard')
    await expect(dialog).toContainText('Installing this removes 4 models')
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
    expect(state.installs).toHaveLength(0)
    await button.click()
    await page.getByTestId('install-guard-confirm').click()
    await expect.poll(() => state.installs.length).toBe(1)
  })

  test('an install that fits starts at once', async ({ page }) => {
    const { state } = await explore(page, { reclaim: { plan: 'fits' } })
    await row(page, 'qwen3-30b-a3b').getByTestId('discover-row-install').click()
    await expect.poll(() => state.installs.length).toBe(1)
    await expect(page.getByTestId('install-guard')).toHaveCount(0)
  })

  test('with reclaim off nothing is asked and nothing is planned', async ({ page }) => {
    const { state, requests } = await explore(page, { reclaim: { enabled: false } }, '/app/models?model=qwen3-30b-a3b')
    await discover(page).getByTestId('discover-install').click()
    await expect.poll(() => state.installs.length).toBe(1)
    expect(installPlans(requests)).toHaveLength(0)
  })

  test('the model page warns before its Install button', async ({ page }) => {
    await explore(page)
    await page.goto('/app/models/qwen3-32b-instruct')
    await expect(page.getByTestId('install-heads-up')).toContainText('Installing this removes 4 models')
  })
})

test.describe('Reclaim - an install stopped by a limit', () => {
  const failed = { name: 'qwen3-32b-instruct', jobID: 'job-9', error: 'storage limit reached', storageLimit: LIMIT }

  test('the pane shows the category, the space needed and why', async ({ page }) => {
    await explore(page, { ledger: { operations: [failed] } }, '/app/models?model=qwen3-32b-instruct')
    const error = discover(page).getByTestId('storage-limit-error')
    await expect(error).toContainText('stopped at a storage limit')
    await expect(error).toContainText('Category: models.')
    await expect(error).toContainText('Space needed: 19.2 GB')
    await expect(error).toContainText('already takes 16 GB of the 20 GB size limit')
    await expect(error.getByRole('link')).toHaveAttribute('href', /group=storage/)
  })

  test('the model page shows the same', async ({ page }) => {
    await explore(page, { ledger: { operations: [failed] } })
    await page.goto('/app/models/qwen3-32b-instruct')
    await expect(page.getByTestId('storage-limit-error')).toContainText('already takes 16 GB of the 20 GB size limit')
  })

  test('an import whose job fails on a limit keeps the facts on the page', async ({ page }) => {
    await page.route('**/models/import-uri', route => route.fulfill({ json: { uuid: 'j', ID: 'j' } }))
    await page.route('**/models/jobs/**', route => route.fulfill({
      json: {
        processed: true, error: {}, message: 'error: storage limit reached',
        storage_limit: failedLimit('min_free'),
      },
    }))
    await page.goto('/app/import-model')
    await page.getByTestId('import-source-input').fill('hf://example/model')
    await page.getByTestId('import-submit').click()
    const error = page.getByTestId('storage-limit-error')
    await expect(error).toContainText('80 GB of the disk must stay free', { timeout: 15_000 })
    await expect(error).toContainText('Space needed: 19.2 GB')
  })
})
