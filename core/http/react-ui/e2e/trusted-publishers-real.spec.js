import { test, expect } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'

const path = '/api/addons/trusted-publishers'
const root = new URL('../../../services/addons/publishers/testdata/root.json', import.meta.url)
const bytes = readFileSync(root)
const digest = createHash('sha256').update(bytes).digest('hex')
const repo = 'registry.example/team/build'
const scope = page => page.getByRole('region', { name: 'Trusted publishers' })
const users = () => JSON.parse(readFileSync(process.env.ADDONS_PUBLISHER_USERS, 'utf8')).users

// No route intercepts: port, accounts, API, owner store and bundled UI are
// all from the same ephemeral test server. Use browser fetch for refusals so
// the owner sees the same origin and request metadata as an actual form.
test('named admin enrolls the imported root, reloads the record and removes it', async ({ context, page, baseURL }) => {
  await context.addCookies([{ name: 'session', value: users().admin.session, url: baseURL }])
  await page.goto('/app/addons?tab=access')
  const ui = scope(page)
  await ui.getByRole('button', { name: 'Add trusted publisher' }).click()
  await ui.getByLabel('Display name').fill('Browser fixture')
  await ui.getByLabel('Public Sigstore trusted-root file').setInputFiles({ name: 'root.json', mimeType: 'application/json', buffer: bytes })
  await ui.getByLabel('Exact OIDC issuer').fill('https://issuer.example')
  await ui.getByLabel('Exact certificate signer identity').fill('build@example.org')
  await ui.getByLabel('Exact OCI repositories').fill(repo)
  await ui.getByRole('button', { name: 'Review publisher' }).click()
  await expect(ui.getByText(digest, { exact: true })).toBeVisible()
  await ui.getByLabel('Expected fingerprint').fill(digest)
  await ui.getByRole('button', { name: 'Add publisher', exact: true }).click()
  await expect(ui.getByRole('status')).toContainText('Publisher added')
  await page.reload()
  await expect(ui.locator('article')).toContainText(digest)
  await ui.getByRole('button', { name: 'Remove publisher' }).click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog).toContainText(repo)
  await dialog.getByRole('button', { name: 'Remove publisher' }).click()
  await expect(ui.getByRole('button', { name: 'Add trusted publisher' })).toBeVisible()
  expect(await page.evaluate(async p => (await (await fetch(p)).json()).publishers, path)).toEqual([])
})

test('synthetic legacy admin cannot mount the panel or call the owner', async ({ page, context, baseURL }) => {
  await context.addCookies([{ name: 'token', value: process.env.ADDONS_PUBLISHER_LEGACY, url: baseURL }])
  const calls = []
  page.on('request', r => { if (new URL(r.url()).pathname.startsWith(path)) calls.push(r.method()) })
  await page.goto('/app/addons?tab=access')
  await expect(page.getByRole('tab', { name: /Host access/ })).toHaveAttribute('aria-selected', 'true')
  const user = await page.evaluate(async () => (await (await fetch('/api/auth/status')).json()).user)
  expect(user).toMatchObject({ id: 'legacy-api-key', role: 'admin', browserSession: false })
  await expect(scope(page)).toHaveCount(0)
  expect(calls).toEqual([])
  for (const [url, method] of [[path, 'GET'], [path + '/preview', 'POST'], [path, 'POST']]) {
    const status = await page.evaluate(async ({ url, method }) => (await fetch(url, { method,
      headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': 'trusted-publishers' },
      body: method === 'POST' ? '{}' : undefined })).status, { url, method })
    expect([401, 403]).toContain(status)
  }
})
