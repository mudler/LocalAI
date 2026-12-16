import { test, expect } from '@playwright/test'
import { ADMIN, MEMBER, app, installedAddon, mockAddons, sessionFor } from './addons-fixtures.js'

const path = '/api/addons/trusted-publishers'
const fingerprint = 'a4'.repeat(32)
const root = Buffer.from('{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1"}\r\n')
const scope = ['registry.example/team/app', 'registry.example/team/other']
const profile = { id: '1'.repeat(32), label: 'Build team', issuer: 'https://issuer.example', identity: 'build@example.org', repositories: scope, fingerprint }
const section = page => page.getByRole('region', { name: 'Trusted publishers' })
const button = (where, name) => where.getByRole('button', { name, exact: true })

async function open(page, session = sessionFor({ ...ADMIN, browserSession: true }, { addons: true })) {
  await page.route('**/api/**', route => route.fulfill({ json: {} }))
  await page.route('**/api/features', route => route.fulfill({ json: { addons: true, addon_navigation: true } }))
  await page.route('**/api/auth/status', route => route.fulfill({ json: session }))
}

async function draft(page) {
  const ui = section(page)
  await button(ui, 'Add trusted publisher').click()
  await ui.getByLabel('Display name').fill(profile.label)
  await ui.getByLabel('Public Sigstore trusted-root file').setInputFiles({ name: 'public.json', mimeType: 'application/json', buffer: root })
  await ui.getByLabel('Exact OIDC issuer').fill(profile.issuer)
  await ui.getByLabel('Exact certificate signer identity').fill(profile.identity)
  await ui.getByLabel('Exact OCI repositories').fill(scope.join('\n'))
  await button(ui, 'Review publisher').click()
  return ui
}

test('adds only the reviewed tuple, reloads it and confirms removal separately', async ({ page }) => {
  let publishers = [], previews = 0, deletes = 0, saved
  await open(page)
  await page.route(`**${path}**`, route => {
    const req = route.request()
    if (req.url().endsWith('/preview')) {
      expect(req.headers()['x-localai-confirm']).toBe('trusted-publishers')
      const body = req.postDataJSON()
      expect(body).toEqual({ label: profile.label, identity: profile.identity, issuer: profile.issuer, repositories: scope, trustedRoot: root.toString('base64') })
      previews++
      return route.fulfill({ json: { fingerprint, repositories: [...scope].reverse(), reviewToken: `review-${previews}` } })
    }
    if (req.method() === 'POST') { expect(req.headers()['x-localai-confirm']).toBe('trusted-publishers'); saved = req.postDataJSON(); publishers = [profile] }
    if (req.method() === 'DELETE') { expect(req.url().endsWith(`/${profile.id}`)).toBe(true); expect(req.headers()['x-localai-confirm']).toBe(profile.id); expect(req.postDataJSON()).toEqual({ revision: 3 }); deletes++; publishers = [] }
    return route.fulfill({ json: { revision: 3, publishers } })
  })
  await page.goto('/app/addons?tab=access')
  const ui = await draft(page)
  const add = button(ui, 'Add publisher')
  await expect(add).toBeDisabled()
  await expect(ui.locator('dd')).toContainText([profile.label, fingerprint, profile.issuer, profile.identity])
  await expect(ui.locator('li')).toHaveText([...scope].reverse())
  await ui.getByLabel('Expected fingerprint').fill('b'.repeat(64))
  await expect(ui.getByText('Fingerprint does not match.', { exact: false })).toBeVisible()
  await expect(add).toBeDisabled()
  await ui.getByLabel('Expected fingerprint').fill(fingerprint)
  await expect(add).toBeEnabled()
  await ui.getByLabel('Exact OIDC issuer').fill('https://different.example')
  await expect(add).toHaveCount(0)
  await ui.getByLabel('Exact OIDC issuer').fill(profile.issuer)
  await button(ui, 'Review publisher').click()
  await expect(ui.getByLabel('Expected fingerprint')).toHaveValue('')
  await ui.getByLabel('Expected fingerprint').fill(fingerprint)
  await ui.getByLabel('Public Sigstore trusted-root file').setInputFiles({ name: 'replacement.json', mimeType: 'application/json', buffer: root })
  await expect(add).toHaveCount(0)
  await button(ui, 'Review publisher').click()
  await expect(add).toBeDisabled()
  await ui.getByLabel('Expected fingerprint').fill(fingerprint)
  await add.click()
  await expect(ui.getByRole('status')).toHaveText('Publisher added for these repositories.')
  expect(saved).toEqual({ issuer: profile.issuer, identity: profile.identity, label: profile.label, repositories: scope, trustedRoot: root.toString('base64'), expectedFingerprint: fingerprint, reviewToken: 'review-3' })
  await page.reload()
  await expect(ui.locator('li')).toHaveText(scope)
  await button(ui, 'Remove publisher').click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog.locator('li')).toHaveText(scope)
  await button(dialog, 'Cancel').click()
  expect(deletes).toBe(0)
  await button(ui, 'Remove publisher').click()
  await button(dialog, 'Remove publisher').click()
  await expect(button(ui, 'Add trusted publisher')).toBeVisible()
  await expect(ui.locator('article')).toHaveCount(0)
  expect(deletes).toBe(1)
})

for (const [name, session] of [['member', sessionFor(MEMBER, { addons: true })], ['no-auth', { authEnabled: false }]]) {
  test(`${name} does not see or request publisher management`, async ({ page }) => {
    let requests = 0
    await open(page, session)
    await page.route(`**${path}**`, route => { requests++; return route.fulfill({ status: 403 }) })
    await page.goto('/app/addons?tab=access')
    await expect(page.getByTestId('addons')).toBeVisible()
    await expect(section(page)).toHaveCount(0)
    expect(requests).toBe(0)
  })
}

test('owner preview and save refusals never show success', async ({ page }) => {
  await open(page)
  let attempts = 0
  await page.route(`**${path}**`, route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { publishers: [] } })
    if (route.request().url().endsWith('/preview')) {
      if (!attempts++) return route.fulfill({ status: 400, json: { error: { type: 'invalid_publisher', message: 'Invalid publisher details or trusted root' } } })
      return route.fulfill({ json: { fingerprint, repositories: scope, reviewToken: 'token' } })
    }
    return route.fulfill({ status: attempts === 2 ? 409 : 503, json: {} })
  })
  await page.goto('/app/addons?tab=access')
  const ui = await draft(page)
  await expect(ui.getByRole('alert')).toContainText('Could not review publisher.')
  for (const msg of ['Publisher policy changed. Review again.', 'Could not save publisher.']) {
    await button(ui, 'Review publisher').click()
    await ui.getByLabel('Expected fingerprint').fill(fingerprint)
    await button(ui, 'Add publisher').click()
    await expect(ui.getByRole('alert')).toContainText(msg)
    await expect(ui.getByRole('status')).toHaveCount(0)
    await expect(button(ui, 'Add publisher')).toHaveCount(0)
  }
})

test('removal on a changed revision needs a fresh list and confirmation', async ({ page }) => {
  await open(page)
  let revision = 6, deletes = 0
  await page.route(`**${path}**`, route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { revision, publishers: [profile] } })
    deletes++
    expect(route.request().postDataJSON()).toEqual({ revision: 6 })
    revision++
    return route.fulfill({ status: 409, json: { error: { type: 'policy_changed' } } })
  })
  await page.goto('/app/addons?tab=access')
  const ui = section(page)
  await button(ui, 'Remove publisher').click()
  await button(page.getByRole('alertdialog'), 'Remove publisher').click()
  await expect(ui.getByRole('alert')).toContainText('Publisher policy changed. Review again.')
  await expect(button(ui, 'Remove publisher')).toHaveCount(0)
  await button(ui, 'Try again').click()
  await button(ui, 'Remove publisher').click()
  await expect(page.getByRole('alertdialog')).toBeVisible()
  expect(deletes).toBe(1)
})


test('installed trust distinguishes a repository-scoped receipt and names its signer', async ({ page }) => {
  await open(page)
  await mockAddons(page, { apps: [app({ admin: { managementUrl: '/app/addons?manage=notes' } })],
    installed: [installedAddon({ verification: 'sha256+sigstore-publisher', signer: profile.identity })] })
  await page.goto('/app/addons?manage=notes')
  const trust = page.getByTestId('addon-manage').getByRole('region', { name: 'Trust' })
  await expect(trust).toContainText('Signature and digest checked with a repository-scoped publisher')
  await expect(trust).toContainText(profile.identity)
})
