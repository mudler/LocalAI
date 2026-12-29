import { test, expect } from './coverage-fixtures.js'
import { adminItem } from './admin-nav.js'
import { mockTraffic } from './traffic-fixtures.js'

test.describe('Traffic models', () => {
  test('lists every model with what the ledger, the buffer and the loader know', async ({ page }) => {
    await mockTraffic(page)
    await page.goto('/app/traffic/models')
    await expect(adminItem(page, '/app/traffic/models')).toHaveAttribute('aria-current', 'page')
    const rows = page.getByTestId('models-table').locator('tbody tr[data-row]')
    await expect(rows.first()).toContainText('qwen3-8b-instruct')
    await expect(rows.first()).toContainText('In memory')
    // Memory held is the backend process's host memory, as reported.
    await expect(rows.first()).toContainText('9.2 GB')
    // A model that is not loaded has no memory to report.
    const bge = page.locator('tr[data-entity="bge-m3"]')
    await expect(bge).toContainText('Not loaded')
    await expect(bge.locator('td.dk-num').last()).toHaveText('-')
    // The failed load of flux-dev is in the backend-operation buffer.
    await expect(page.locator('tr[data-entity="flux-dev"]')).toContainText('1')
    // A row's concatenated text can contain llama-cpp followed by 99 requests.
    await expect(page.getByText(/\bp(?:50|95|99)\b/i)).toHaveCount(0)
  })

  test('a row opens in place with the split, the buffer and the links', async ({ page }) => {
    await mockTraffic(page)
    await page.goto('/app/traffic/models')
    await page.getByRole('button', { name: 'Show details for flux-dev' }).click()
    const detail = page.getByTestId('model-detail')
    await expect(detail).toContainText('out of memory')
    await expect(detail.getByRole('link', { name: 'Backend logs' })).toHaveAttribute('href', /backend-logs\/flux-dev/)
    await expect(detail.getByRole('link', { name: 'Backend operations' })).toHaveAttribute('href', /traces\?tab=backend&q=flux-dev/)
    await expect(detail).toContainText('GPU memory per model is not reported')
  })

  test('searches by name', async ({ page }) => {
    await mockTraffic(page)
    await page.goto('/app/traffic/models')
    await page.getByLabel('Search models').fill('kokoro')
    await expect(page.getByTestId('models-table').locator('tbody tr[data-row]')).toHaveCount(1)
  })

  test('with nothing installed or used it names the next step', async ({ page }) => {
    await mockTraffic(page, { scenario: 'empty' })
    await page.route('**/system', route => route.fulfill({ json: { backends: [], loaded_models: [] } }))
    await page.goto('/app/traffic/models')
    await expect(page.getByTestId('models-empty')).toContainText('No models yet')
  })
})

test('the old GPU and host address leads to Workers', async ({ page }) => {
  await mockTraffic(page)
  await page.goto('/app/traffic/host')
  await expect(page).toHaveURL(/\/app\/nodes$/)
})
