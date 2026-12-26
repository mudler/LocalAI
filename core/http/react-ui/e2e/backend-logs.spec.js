import { test, expect } from './coverage-fixtures.js'
import { adminItem } from './admin-nav.js'
import { LOG_LINES, NODES, mockOperate } from './operate-fixtures.js'

// The Logs page: the models with a log or a failed load, and the viewer of one
// log. The viewer searches, filters by severity, follows the end, links to a
// line, and says why a model did not start.

const FAILED = {
  model: 'qwen3-8b-instruct', replica: 0, backend: 'llama-cpp', status: 'failed', error: 'could not load model',
  started_at: '2026-10-08T14:31:50Z', ended_at: '2026-10-08T14:31:54.123456789Z',
}

async function openLogs(page, { lines = LOG_LINES, path = '/app/backend-logs/qwen3-8b-instruct', ...rest } = {}) {
  await mockOperate(page, rest)
  await page.routeWebSocket(/\/ws\/(nodes\/[^/]+\/)?backend-logs\//, ws => {
    ws.send(JSON.stringify({ type: 'initial', lines }))
  })
  await page.goto(path)
}

const lineRows = page => page.locator('[data-log-line]')
const search = page => page.getByRole('searchbox', { name: 'Search this log' }).or(page.getByRole('textbox', { name: 'Search this log' }))

test.describe('Backend Logs', () => {
  test('names the model and its state', async ({ page }) => {
    await openLogs(page)
    await expect(page.locator('.lv-name')).toHaveText('qwen3-8b-instruct')
    await expect(page.getByTestId('log-state')).toHaveText('Loaded')
  })

  test('marks the line that reports an error, from its text', async ({ page }) => {
    await openLogs(page)
    await expect(lineRows(page)).toHaveCount(5)
    await expect(lineRows(page).nth(3)).toContainText('out of memory')
    await expect(lineRows(page).nth(3)).toHaveAttribute('data-level', 'error')
  })

  test('Errors keeps the lines that report one', async ({ page }) => {
    await openLogs(page)
    await page.getByRole('button', { name: /^Errors/ }).click()
    await expect(lineRows(page)).toHaveCount(1)
    await page.getByRole('button', { name: 'All', exact: true }).click()
    await expect(lineRows(page)).toHaveCount(5)
  })

  test('search counts the matches and moves between them', async ({ page }) => {
    await openLogs(page)
    await search(page).fill('backend')
    await expect(page.getByText('2 of 2')).toBeVisible()
    await page.getByRole('button', { name: 'Previous match' }).click()
    await expect(page.getByText('1 of 2')).toBeVisible()
    await search(page).fill('nothing like this')
    await expect(page.getByText('No match')).toBeVisible()
  })

  test('View hides the times', async ({ page }) => {
    await openLogs(page)
    await expect(page.locator('.lx-row__time').first()).toBeVisible()
    await page.getByRole('button', { name: 'View' }).click()
    await page.getByRole('switch', { name: 'Times', exact: true }).click()
    await expect(page.locator('.lx-row__time')).toHaveCount(0)
  })

  test('follows by default and can be paused', async ({ page }) => {
    await openLogs(page)
    const follow = page.getByTestId('log-follow')
    await expect(follow).toHaveAttribute('aria-pressed', 'true')
    await follow.click()
    await expect(follow).toHaveAttribute('aria-pressed', 'false')
    await page.getByTestId('log-new-lines').click()
    await expect(follow).toHaveAttribute('aria-pressed', 'true')
  })

  test('the time of a line puts the line in the address', async ({ page }) => {
    await openLogs(page)
    await page.locator('.lx-row__time').nth(2).click()
    await expect(page).toHaveURL(/from=2026-10-08T14/)
    await expect(lineRows(page).nth(2)).toHaveAttribute('data-mark', 'true')
  })

  test('Download offers the visible lines as a file', async ({ page }) => {
    await openLogs(page)
    const download = page.waitForEvent('download')
    await page.getByRole('button', { name: 'Download' }).click()
    expect((await download).suggestedFilename()).toMatch(/^qwen3-8b-instruct-\d{4}-\d{2}-\d{2}\.log$/)
  })

  test('Clear hides the lines at once and wipes them when the window ends', async ({ page }) => {
    await openLogs(page)
    const calls = []
    await page.route('**/api/backend-logs/qwen3-8b-instruct/clear', route => { calls.push('clear'); return route.fulfill({ json: {} }) })
    await page.getByRole('button', { name: 'View' }).click()
    await page.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(lineRows(page)).toHaveCount(0)
    expect(calls).toEqual([])
    await expect.poll(() => calls, { timeout: 15_000 }).toEqual(['clear'])
  })

  test('Undo brings the lines back and never calls the server', async ({ page }) => {
    await openLogs(page)
    const calls = []
    await page.route('**/api/backend-logs/qwen3-8b-instruct/clear', route => { calls.push('clear'); return route.fulfill({ json: {} }) })
    await page.getByRole('button', { name: 'View' }).click()
    await page.getByRole('button', { name: 'Clear', exact: true }).click()
    await page.getByTestId('logs-undo-toast').getByRole('button', { name: 'Undo' }).click()
    await expect(lineRows(page)).toHaveCount(5)
    await page.waitForTimeout(7_000)
    expect(calls).toEqual([])
  })

  test('says so when a loaded model has printed nothing', async ({ page }) => {
    await openLogs(page, { lines: [] })
    await expect(page.getByTestId('log-empty')).toContainText('Nothing printed yet')
  })

  test('a failed load says why and shows the line', async ({ page }) => {
    await openLogs(page, { loaded: [], outcomes: [FAILED] })
    await expect(page.getByTestId('log-state')).toHaveText('Did not start')
    await expect(page.getByTestId('log-failure-line')).toContainText('out of memory')
    await expect(page.locator('[data-mark]')).toContainText('out of memory')
  })

  test('a backend that never started shows the error of the server alone', async ({ page }) => {
    await openLogs(page, { loaded: [], lines: [], outcomes: [FAILED] })
    await expect(page.getByTestId('log-failure-reason')).toContainText('could not load model')
    await expect(page.getByTestId('log-empty')).toHaveCount(0)
  })

  test('without a record nothing is called a failure', async ({ page }) => {
    await openLogs(page, { loaded: [] })
    await expect(page.getByTestId('log-state')).toHaveText('Not loaded')
    await expect(page.getByTestId('log-failure')).toHaveCount(0)
  })

  test('the list switches to another model', async ({ page }) => {
    await openLogs(page)
    await page.getByTestId('logs-processes').getByRole('link', { name: /whisper-large-v3/ }).click()
    await expect(page).toHaveURL(/\/app\/backend-logs\/whisper-large-v3$/)
  })

  test('the Logs page lists the models that have output', async ({ page }) => {
    await mockOperate(page)
    await page.goto('/app/backends')
    await adminItem(page, '/app/backend-logs').click()
    await expect(page).toHaveURL(/\/app\/backend-logs$/)
    const list = page.getByTestId('logs-processes')
    await expect(list.getByRole('link', { name: /qwen3-8b-instruct/ })).toHaveAttribute('href', '/app/backend-logs/qwen3-8b-instruct')
    await expect(adminItem(page, '/app/backend-logs')).toHaveAttribute('aria-current', 'page')
  })

  test('says so when no model has printed anything', async ({ page }) => {
    await mockOperate(page, { loaded: [] })
    await page.route('**/api/backend-logs', route => route.fulfill({ json: [] }))
    await page.goto('/app/backend-logs')
    await expect(page.getByText('No model has printed anything')).toBeVisible()
  })

  test('a model on several workers has a button for each', async ({ page }) => {
    await openLogs(page, {
      distributed: true, nodes: NODES.slice(0, 3), loaded: [],
      nodeModels: ['n1', 'n2'].map(id => ({ node_id: id, model_name: 'qwen3-8b-instruct', replica_index: 0, state: 'loaded' })),
      outcomes: [{ ...FAILED, node_id: 'n3', node_name: 'gpu-box-3' }],
    })
    await page.unroute('**/api/backend-logs')
    await page.route('**/api/backend-logs', route => route.fulfill({ json: [] }))
    await page.reload()
    await expect(page.getByTestId('log-state')).toHaveText('Loaded on 2 of 3 workers')
    await expect(page.getByTestId('log-failure')).toContainText('gpu-box-3')
    await page.getByTestId('log-workers').getByRole('button', { name: /gpu-box-1/ }).click()
    await expect(page).toHaveURL(/worker=n1/)
    await expect(page.getByTestId('log-failure')).toHaveCount(0)
  })

  test('fits a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await openLogs(page)
    await expect(lineRows(page)).toHaveCount(5)
    await expect(page.getByRole('link', { name: 'All logs' })).toBeVisible()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(1)
  })
})
