// SPDX-License-Identifier: MIT
import { test, expect } from './coverage-fixtures.js'
import { mockAccess } from './access-fixtures.js'

// The gallery simulator page: an administrator loads an entry file, pastes the
// base config of a loopback url:, runs the simulation and reads the issues, the
// files and the config that would be written. Nothing is installed.

const REPORT = {
  ok: false,
  entries: [{
    name: 'local-model',
    ok: false,
    backend: 'llama-cpp',
    issues: [{ level: 'error', message: 'file "../x.gguf" leaves the models directory' }],
    files: [{ filename: 'local-model.gguf', uri: 'https://example.com/m.gguf', sha256: '', probe: 'skipped', issues: [] }],
    config_yaml: 'name: local-model\nbackend: llama-cpp\n',
  }],
}

async function boot(page) {
  await page.route(/\/(api|v1|models|backends|system|version)(\/|\?|$)/, route => route.fulfill({ json: {} }))
  await mockAccess(page)
  await page.goto('/app/gallery-simulator')
}

test('an administrator simulates an entry with a pasted base config and reads the result', async ({ page }) => {
  await boot(page)
  const posts = []
  await page.route('**/models/simulate', route => {
    posts.push(route.request().postDataJSON())
    return route.fulfill({ json: REPORT })
  })
  await expect(page.getByTestId('gsim-run')).toBeDisabled()
  await page.getByTestId('gsim-entry-file').setInputFiles({
    name: 'entry.yaml', mimeType: 'text/yaml',
    buffer: Buffer.from('name: local-model\nurl: http://127.0.0.1:9000/base.yaml\n'),
  })
  await expect(page.getByTestId('gsim-entry-input')).toHaveValue(/local-model/)
  await expect(page.getByTestId('gsim-base-needed')).toBeVisible()
  await page.getByTestId('gsim-base-input').fill('backend: llama-cpp\n')
  await expect(page.getByTestId('gsim-base-needed')).toHaveCount(0)
  await page.getByTestId('gsim-run').click()
  await expect(page.getByTestId('gsim-report-status')).toContainText('Some entries have errors')
  await expect(page.getByTestId('gsim-issues').first()).toContainText('leaves the models directory')
  await expect(page.getByTestId('gsim-file-detail')).toContainText('local-model.gguf')
  await expect(page.getByTestId('gsim-config-0')).toContainText('backend: llama-cpp')
  expect(posts).toEqual([{ entry: 'name: local-model\nurl: http://127.0.0.1:9000/base.yaml\n', base_config: 'backend: llama-cpp\n', probe: false }])
})

test('the page is reached from the import page, not from the Administration sidebar', async ({ page }) => {
  await boot(page)
  await page.goto('/app/operate')
  await expect(page.locator('[data-testid="admin-nav"] a[data-admin-item="/app/gallery-simulator"]')).toHaveCount(0)
  await page.goto('/app/import-model')
  await page.getByTestId('import-simulator-link').click()
  await expect(page).toHaveURL(/\/app\/gallery-simulator/)
  await expect(page.getByTestId('gallery-simulator')).toBeVisible()
})
