import { test, expect } from './coverage-fixtures.js'
import { mockSwarm } from './swarm-fixtures.js'
import { gpuHost, mockOperate } from './operate-fixtures.js'
import { localTelemetry, telemetryNodes } from './telemetry-fixtures.js'
import { mockHistory } from './history-fixtures.js'

// The stored history of a machine: the window of the four charts with what it
// adds up to, the History tab with a bar for each day, and the History view of
// the Workers page. Every call is stubbed.

const DASH = '–'

async function openWorker(page, { path = '/app/nodes/n-gpu1', stored = true } = {}) {
  const log = []
  await mockSwarm(page, { nodes: telemetryNodes('full') })
  await mockHistory(page, { stored, log })
  await page.goto(path)
  await expect(page.getByTestId('node-detail')).toBeVisible({ timeout: 15_000 })
  return log
}

async function openMachine(page, { path = '/app/nodes', stored = true } = {}) {
  const log = []
  await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], user: { id: 'admin', name: 'Admin', role: 'admin', provider: 'local' } } }))
  await mockOperate(page, { resources: gpuHost(), telemetry: localTelemetry('full') })
  await mockHistory(page, { stored, log })
  await page.goto(path)
  await expect(page.getByTestId('local-machine')).toBeVisible({ timeout: 15_000 })
  return log
}

const stat = (page, tile, id) => page.getByTestId(`tile-${tile}-summary`).locator(`[data-stat="${id}"] dd`)
const pick = (page, window) => page.getByTestId(`window-${window}`)

test.describe('Window picker', () => {
  test('the four charts follow the window, with what it adds up to', async ({ page }) => {
    const log = await openWorker(page)
    await expect(pick(page, '1h')).toHaveAttribute('aria-checked', 'true')
    await expect(stat(page, 'throughput', 'tokens')).toHaveText('91.2K')
    await pick(page, '24h').click()
    await expect(page).toHaveURL(/window=24h/)
    await expect(stat(page, 'throughput', 'tokens')).toHaveText('1.8M')
    await expect(stat(page, 'throughput', 'average')).toHaveText('44.1 tok/s')
    await expect(stat(page, 'throughput', 'beaten')).toHaveText('21.3 tok/s')
    await expect(stat(page, 'throughput', 'firstToken')).toHaveText('0.31 s · p95 1.25 s')
    await expect(stat(page, 'gpu', 'average')).toHaveText('41%')
    await expect(stat(page, 'gpu', 'peak')).toHaveText('100%')
    await expect(stat(page, 'vram', 'peak')).toHaveText('91%')
    await expect(stat(page, 'power', 'average')).toHaveText('180 W')
    await expect(stat(page, 'power', 'energy')).toHaveText('4.31 kWh')
    for (const id of ['throughput', 'gpu', 'vram', 'power']) await expect(page.getByTestId(`tile-${id}`)).toContainText('24 h ago')
    expect(log.some(path => path.endsWith('window=24h'))).toBe(true)
    // The value of now does not change with the window.
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
  })

  test('a change of window is read at once, and the keyboard moves it', async ({ page }) => {
    const log = await openWorker(page, { path: '/app/nodes/n-gpu1?window=6h' })
    await expect(pick(page, '6h')).toHaveAttribute('aria-checked', 'true')
    await pick(page, '6h').focus()
    await page.keyboard.press('ArrowRight')
    await expect(pick(page, '24h')).toHaveAttribute('aria-checked', 'true')
    await page.keyboard.press('ArrowRight')
    await expect.poll(() => log.some(path => path.endsWith('window=7d')), { timeout: 5000 }).toBe(true)
    await expect(page.getByTestId('tile-gpu')).toContainText('7 days ago')
  })

  test('a server without stored history offers the hour alone and says why', async ({ page }) => {
    await openWorker(page, { path: '/app/nodes/n-gpu1?window=7d', stored: false })
    await expect(pick(page, '7d')).toBeDisabled()
    await expect(pick(page, '1h')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('window-picker')).toContainText('keeps the last hour only')
  })

  test('This machine has the same picker', async ({ page }) => {
    const log = await openMachine(page)
    await pick(page, '7d').click()
    await expect(stat(page, 'power', 'energy')).toHaveText('4.31 kWh')
    expect(log).toContain('/api/resources/history?window=7d')
  })
})

test.describe('History tab', () => {
  test('a bar for each day, gaps where nothing is known and a part of a day marked', async ({ page }) => {
    await openWorker(page)
    await page.getByRole('tab', { name: 'History', exact: true }).click()
    await expect(page).toHaveURL(/tab=history/)
    const tokens = page.getByTestId('days-tokens')
    // 30 days, 5 days before the first reading and 2 days without data.
    await expect(tokens.locator('g[data-day]')).toHaveCount(23)
    // The idle day has a baseline and no bar.
    await expect(tokens.locator('rect')).toHaveCount(22)
    await expect(tokens.locator('g[data-partial]')).toHaveCount(1)
    await expect(page.getByTestId('days-tokens-sub')).toContainText('part of the day')
    // No speed on the idle day: it is a gap there.
    await expect(page.getByTestId('days-speed').locator('g[data-day]')).toHaveCount(22)
    await tokens.getByRole('img').focus()
    for (let i = 0; i < 4; i++) await page.keyboard.press('ArrowLeft')
    await expect(page.getByTestId('days-tokens-value')).toHaveText(DASH)
    await expect(page.getByTestId('days-tokens-sub')).toContainText('no data')
  })

  test('the last 7 days stand against the 7 before, and the range changes', async ({ page }) => {
    const log = await openWorker(page, { path: '/app/nodes/n-gpu1?tab=history' })
    await expect(page.getByTestId('week-tokens')).toContainText('6.9M')
    await expect(page.getByTestId('week-tokens')).toContainText('+15% on the 7 days before (6M)')
    await expect(page.getByTestId('week-speed')).toContainText('46.2')
    await expect(page.getByTestId('week-speed')).toContainText('-5% on the 7 days before (48.6 tok/s)')
    await expect(page.getByTestId('history-note')).toContainText('5 of the last 7')
    await page.getByTestId('range-90').click()
    await expect.poll(() => log.some(path => path.endsWith('days=90'))).toBe(true)
    await page.getByTestId('range-7').click()
    await expect(page.getByTestId('days-tokens').locator('g[data-day]')).toHaveCount(5)
    await page.getByText('Show as a table').click()
    await expect(page.locator('.wk-history__table tbody tr')).toHaveCount(7)
  })

  test('This machine has a History tab', async ({ page }) => {
    const log = await openMachine(page)
    await page.getByRole('tab', { name: 'History', exact: true }).click()
    await expect(page.getByTestId('week-tokens')).toContainText('6.9M')
    await expect(page.getByTestId('tile-throughput')).toHaveCount(0)
    expect(log.some(path => path.startsWith('/api/resources/history/daily?days=30'))).toBe(true)
    await page.getByRole('tab', { name: 'Now', exact: true }).click()
    await expect(page.getByTestId('tile-throughput')).toBeVisible()
  })

  test('a server without stored history says so', async ({ page }) => {
    await openMachine(page, { path: '/app/nodes?tab=history', stored: false })
    await expect(page.getByTestId('history-off')).toContainText('no history beyond the last hour')
  })

  test('a failed read is an error with a retry, not an empty history', async ({ page }) => {
    await mockSwarm(page, { nodes: telemetryNodes('full') })
    let fail = true
    await mockHistory(page)
    await page.route('**/api/nodes/n-gpu1/history/daily*', route => (fail ? route.fulfill({ status: 500, json: { error: { message: 'database is closed' } } }) : route.fallback()))
    await page.goto('/app/nodes/n-gpu1?tab=history')
    await expect(page.getByTestId('history-error')).toContainText('Could not load the history.')
    fail = false
    await page.getByTestId('history-error').getByRole('button', { name: 'Try again' }).click()
    await expect(page.getByTestId('days-history')).toBeVisible()
  })
})

test.describe('History view of the Workers page', () => {
  test('cluster tokens per day and a table of the workers', async ({ page }) => {
    const log = []
    await mockSwarm(page, { nodes: telemetryNodes('full') })
    await mockHistory(page, { log })
    await page.goto('/app/nodes')
    await page.getByRole('radio', { name: 'History' }).click()
    await expect(page.getByTestId('days-tokens')).toContainText('Cluster tokens per day')
    const table = page.getByTestId('history-workers')
    await expect(table.locator('tbody tr')).toHaveCount(4)
    await expect(table.locator('tr[data-entity="gpu-box-1"]')).toContainText('1.8M')
    await expect(table.locator('tr[data-entity="gpu-box-0"]')).toContainText('removed')
    await expect(table.locator('tr[data-entity="gpu-box-0"]').getByRole('link')).toHaveCount(0)
    await expect(table.locator('tr[data-entity="gpu-box-3"]')).toContainText(DASH)
    expect(log).toContain('/api/nodes/history/daily?days=30')
    await table.getByRole('link', { name: 'gpu-box-1' }).click()
    await expect(page).toHaveURL(/\/app\/nodes\/n-gpu1\?tab=history/)
  })
})

// The history is not a list of workers: nothing to search, filter or sort. The
// view switch stays where it was.
async function checkControls(page, names) {
  await mockSwarm(page, { nodes: telemetryNodes('full') })
  await mockHistory(page)
  await page.goto('/app/nodes')
  await expect(page.getByTestId('nodes-table')).toBeVisible({ timeout: 15_000 })
  const bar = page.getByTestId('view-bar')
  const place = await bar.boundingBox()
  await expect(bar.getByRole('radio')).toHaveCount(names.length)
  for (const name of [...names, names[0]]) {
    await bar.getByRole('radio', { name }).click()
    await expect(bar.getByRole('radio', { name })).toHaveAttribute('aria-checked', 'true')
    expect(await bar.boundingBox()).toEqual(place)
    const shown = String(name).includes('History') ? 0 : 1
    await expect(page.getByTestId('admin-filters')).toHaveCount(shown)
    await expect(page.getByTestId('admin-filters-button')).toHaveCount(shown)
    await expect(page.locator('.admin-filters__sort select')).toHaveCount(shown)
    if (!shown) await expect(page.getByRole('searchbox')).toHaveCount(0)
  }
}

test.describe('Controls of the History view', () => {
  test('search, filters and sort are hidden and the view switch does not move', async ({ page }) => {
    await checkControls(page, [/^List$/, /^Map$/, /Running models/, /^History$/])
  })

  test.describe('on a phone', () => {
    test.use({ viewport: { width: 390, height: 844 } })
    test('the same, without the map', async ({ page }) => {
      await checkControls(page, [/^List$/, /Running models/, /^History$/])
    })
  })
})

test.describe('History on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  for (const path of ['/app/nodes/n-gpu1?window=24h', '/app/nodes/n-gpu1?tab=history']) {
    test(`nothing scrolls sideways: ${path}`, async ({ page }) => {
      await openWorker(page, { path })
      await expect(page.getByTestId('window-picker')).toBeVisible()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
    })
  }

  test('the History view of the cluster fits', async ({ page }) => {
    await mockSwarm(page, { nodes: telemetryNodes('full') })
    await mockHistory(page)
    await page.goto('/app/nodes')
    await page.getByRole('radio', { name: 'History' }).click()
    await expect(page.getByTestId('history-workers')).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })
})
