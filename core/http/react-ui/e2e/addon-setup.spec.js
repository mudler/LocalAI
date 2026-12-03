import { test, expect } from './coverage-fixtures.js'
import { ADMIN, MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'
import { mockHome } from './home-fixtures.js'

// The setup page an add-on holds. The apps API is a stand-in: who is told of a
// setup page, and which add-on holds it, are the server's and are covered by
// the Go specs. Here: what the browser does with the answer.

const shots = process.env.SETUP_SHOTS
const PATH = '/app/addons/fixture-distro/welcome'
const holder = (over = {}) => ({ addonId: 'fixture-distro', path: PATH, pending: true, available: true, ...over })
const distro = app({ id: 'fixture-distro', name: 'fixture-distro', title: 'Distro', icon: undefined, mainPage: undefined })

// `setup` is read at every request, so a spec can change what the owner says.
async function scene(page, { user = ADMIN, setup = holder(), status, features } = {}) {
  const state = { setup, asked: 0 }
  await mockHome(page, { loaded: [], models: [], chatModels: [] })
  await mockAddons(page, { apps: [distro] })
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, { addons: true }) }))
  if (features) await page.route('**/api/features', route => route.fulfill({ json: features }))
  await page.route(/\/api\/addons\/apps$/, route => {
    state.asked += 1
    if (status) return route.fulfill({ status, json: { error: { type: 'owner_unavailable' } } })
    return route.fulfill({ json: { apps: [distro], ...(state.setup ? { setup: state.setup } : {}) } })
  })
  return state
}

const at = (page) => new URL(page.url()).pathname
const notice = (page) => page.getByTestId('home-setup-notice')
const bar = (page) => page.getByTestId('setup-bar')
const firstRun = (page) => page.getByTestId('home-first-run')

test('an administrator lands on the setup page while it is pending', async ({ page }) => {
  await scene(page)
  await page.goto('/app')
  await expect(bar(page)).toBeVisible()
  expect(at(page)).toBe(PATH)
})

test('the setup page can go home without a loop, and the person can return', async ({ page }) => {
  await scene(page)
  await page.goto('/app')
  await expect(bar(page)).toBeVisible()
  // The same move an add-on makes when it sends the person home early.
  await page.getByRole('navigation').getByRole('link', { name: 'Home' }).click()
  await expect(notice(page)).toContainText('Setup is not finished')
  await expect(firstRun(page)).toBeVisible()
  expect(at(page)).toBe('/app')
  await notice(page).getByRole('button', { name: 'Continue setup' }).click()
  await expect(bar(page)).toBeVisible()
  expect(at(page)).toBe(PATH)
})

test('Skip for now leaves the page for the whole session', async ({ page }) => {
  await scene(page)
  await page.goto('/app')
  await bar(page).getByRole('button', { name: 'Skip for now' }).click()
  await expect(firstRun(page)).toBeVisible()
  await expect(notice(page)).toHaveCount(0)
  await page.reload()
  await expect(firstRun(page)).toBeVisible()
  await expect(notice(page)).toHaveCount(0)
  expect(at(page)).toBe('/app')
})

test('only the home route sends a person there', async ({ page }) => {
  await scene(page)
  for (const path of ['/app/settings', '/app/models', '/app/addons', '/app/account']) {
    await page.goto(path)
    await expect(page.getByRole('navigation').first()).toBeVisible()
    // Longer than a redirect takes: these pages poll, so they are never idle.
    await page.waitForTimeout(1000)
    expect(at(page)).toBe(path)
  }
})

// The server leaves `setup` out for them; the stand-in sends it all the same.
test('a person who is not an administrator is not sent there', async ({ page }) => {
  await scene(page, { user: MEMBER })
  await page.goto('/app')
  await expect(page.locator('.home-wizard')).toBeVisible()
  expect(at(page)).toBe('/app')
  await expect(notice(page)).toHaveCount(0)
})

for (const theme of ['light', 'dark']) {
  test(`an add-on that does not run leaves the first-run screen with a notice, ${theme}`, async ({ page }) => {
    await page.addInitScript(t => localStorage.setItem('localai-theme', t), theme)
    await scene(page, { setup: holder({ available: false }) })
    await page.goto('/app')
    await expect(notice(page)).toContainText('Setup is not available right now')
    await expect(notice(page)).toContainText('Distro')
    await expect(firstRun(page)).toBeVisible()
    expect(at(page)).toBe('/app')
    if (shots) await page.screenshot({ path: `${shots}/setup-unavailable-${theme}.png`, fullPage: true })
  })
}

test('Try again opens the page once the add-on runs', async ({ page }) => {
  const state = await scene(page, { setup: holder({ available: false }) })
  await page.goto('/app')
  await expect(notice(page)).toBeVisible()
  state.setup = holder()
  await notice(page).getByRole('button', { name: 'Try again' }).click()
  await expect(bar(page)).toBeVisible()
  expect(at(page)).toBe(PATH)
})

test('after the setup is done nothing leads there', async ({ page }) => {
  await scene(page, { setup: holder({ pending: false }) })
  await page.goto('/app')
  await expect(firstRun(page)).toBeVisible()
  await expect(notice(page)).toHaveCount(0)
  expect(at(page)).toBe('/app')
})

test('the bar goes when the add-on says the setup is done', async ({ page }) => {
  const state = await scene(page)
  await page.goto('/app')
  await expect(bar(page)).toBeVisible()
  state.setup = holder({ pending: false })
  await expect(bar(page)).toHaveCount(0, { timeout: 15_000 })
})

for (const [name, options] of [
  ['no add-on holds a setup page', { setup: null }],
  ['the add-on owner does not answer', { status: 503 }],
  ['the path is not a page of that add-on', { setup: holder({ path: '//elsewhere.example/' }) }],
]) {
  test(`the first-run screen shows as usual when ${name}`, async ({ page }) => {
    await scene(page, options)
    await page.goto('/app')
    await expect(firstRun(page)).toBeVisible()
    await expect(notice(page)).toHaveCount(0)
    expect(at(page)).toBe('/app')
  })
}

test('with add-ons off the apps are not asked for', async ({ page }) => {
  const state = await scene(page, { features: { addons: false } })
  await page.goto('/app')
  await expect(firstRun(page)).toBeVisible()
  expect(state.asked).toBe(0)
})

test('the first account is created as before, then the setup page opens', async ({ page }) => {
  await scene(page)
  let registered = false
  await page.route('**/api/auth/status', route => route.fulfill({
    json: registered ? sessionFor(ADMIN, { addons: true }) : { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], hasUsers: false, user: null },
  }))
  await page.route('**/api/auth/register', route => { registered = true; return route.fulfill({ json: {} }) })
  await page.goto('/app')
  await expect(page).toHaveURL(/\/login/)
  await page.locator('input[type="email"]').fill(ADMIN.email)
  const passwords = page.locator('input[type="password"]')
  if (await passwords.count() === 0) await page.locator('form button[type="submit"]').click()
  await passwords.first().fill('a long enough passphrase 42')
  await passwords.nth(1).fill('a long enough passphrase 42')
  await page.locator('form button[type="submit"]').click()
  // The submit loads the app again, and that load counts against this wait.
  await expect(bar(page)).toBeVisible({ timeout: 15_000 })
  expect(at(page)).toBe(PATH)
})

test('a full load of the home address does not redirect a second time', async ({ page }) => {
  await scene(page)
  await page.goto('/app')
  await expect(bar(page)).toBeVisible()
  // What a plain link or location.href on the setup page does.
  await page.goto('/app')
  await expect(notice(page)).toContainText('Setup is not finished')
  await page.reload()
  await expect(notice(page)).toContainText('Setup is not finished')
  expect(at(page)).toBe('/app')
})

// The owner's side of an install from a file; `onInstall` says what it changes.
async function approvable(page, onInstall) {
  const id = 'c'.repeat(32)
  const digest = 'sha256:' + 'd'.repeat(64)
  const file = {
    fileId: id, name: 'distro.zip', size: 1024, sha256: 'd'.repeat(64), addonId: 'fixture-distro', title: 'Distro', version: '1.0.0',
    platform: 'linux/amd64', api: { min: 2, max: 2 }, required: ['setup.complete'], optional: [],
    installed: false, installedVersion: '', relation: 'new', source: 'local-file', origin: 'local file, unsigned',
  }
  await page.route(/\/api\/addons\/files(\/[0-9a-f]+)?$/, route => (route.request().method() === 'DELETE' ? route.fulfill({ status: 204 }) : route.fulfill({ json: file })))
  await page.route(/\/api\/addons\/host-grants(\/.*)?(\?.*)?$/, route => {
    const path = new URL(route.request().url()).pathname
    if (path.endsWith('/preview')) {
      return route.fulfill({ json: {
        addonId: 'fixture-distro', title: 'Distro', digest, version: '1.0.0', installed: false, official: false, revision: 4, nonce: 'n1',
        requested: { required: ['setup.complete'], optional: [] }, canInstall: true, blockedRequired: [], added: [], blanket: { applies: false },
        ops: [{ name: 'setup.complete', title: 'Finish the setup page', text: 'Say that the setup is done.', risk: 'changes data', status: 'not_allowed' }],
      } })
    }
    if (path.endsWith('/install')) {
      onInstall()
      const body = route.request().postDataJSON()
      return route.fulfill({ json: { payload: { OperationID: body.operationId, AddonID: body.addonId, Phase: 'completed', Generation: 1 } } })
    }
    return route.fulfill({ json: { revision: 4, locked: false, blanket: { mode: 'off' }, floor: { source: 'file', addons: [] }, deny: { file: {}, ui: {} }, addons: [] } })
  })
}

async function approve(page) {
  await page.goto('/app/addons')
  await page.getByTestId('install-file-input').setInputFiles({ name: 'distro.zip', mimeType: 'application/zip', buffer: Buffer.from('PK') })
  await page.getByTestId('install-dialog').getByTestId('install-confirm').click()
}

const closeDialog = (page) => page.getByTestId('install-dialog').getByRole('button', { name: 'Close' })

// Approves while the add-on is not ready; `ready` makes it so later.
async function approveNotReady(page) {
  const state = await scene(page, { setup: null })
  await approvable(page, () => { state.setup = holder({ available: false }) })
  await approve(page)
  await closeDialog(page).click()
  return () => { state.setup = holder() }
}

test('a person who went elsewhere after approving is not moved', async ({ page }) => {
  const ready = await approveNotReady(page)
  await page.getByRole('navigation').getByRole('link', { name: 'Models', exact: true }).click()
  await expect(page).toHaveURL(/\/app\/models/)
  ready()
  await page.waitForTimeout(5000)
  expect(at(page)).toBe('/app/models')
  // The redirect is not used up: the home page still opens the setup page.
  await page.getByRole('navigation').getByRole('link', { name: 'Home' }).click()
  await expect(bar(page)).toBeVisible()
})

test('a full load after approving ends the wait', async ({ page }) => {
  const ready = await approveNotReady(page)
  await page.reload()
  ready()
  await page.waitForTimeout(5000)
  expect(at(page)).toBe('/app/addons')
})

test('a person who typed on the page after approving is not moved', async ({ page }) => {
  const ready = await approveNotReady(page)
  await page.evaluate(() => {
    const input = document.createElement('input')
    input.setAttribute('aria-label', 'draft')
    document.querySelector('main').prepend(input)
  })
  await page.getByLabel('draft').fill('half a sentence')
  ready()
  await page.waitForTimeout(5000)
  expect(at(page)).toBe('/app/addons')
})

test('after an approval the setup page opens, once', async ({ page }) => {
  const state = await scene(page, { setup: null })
  // Not ready at once: the add-on is installed before its process runs.
  await approvable(page, () => {
    state.setup = holder({ available: false })
    setTimeout(() => { state.setup = holder() }, 3000)
  })
  await approve(page)
  // The dialog that reports the install is not taken from under the person.
  await expect(closeDialog(page)).toBeVisible()
  await page.waitForTimeout(6000)
  expect(at(page)).toBe('/app/addons')
  await closeDialog(page).click()
  await expect(bar(page)).toBeVisible()
  expect(at(page)).toBe(PATH)
  await page.getByRole('navigation').getByRole('link', { name: 'Home' }).click()
  await expect(notice(page)).toContainText('Setup is not finished')
  await page.waitForTimeout(3000)
  expect(at(page)).toBe('/app')
})

test('an approval of an add-on that does not hold the setup page moves nobody', async ({ page }) => {
  const state = await scene(page, { setup: null })
  await approvable(page, () => { state.setup = holder({ addonId: 'other', path: '/app/addons/other/welcome' }) })
  await approve(page)
  await page.waitForTimeout(5000)
  expect(at(page)).toBe('/app/addons')
})
