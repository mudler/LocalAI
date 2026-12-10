import { test, expect } from './coverage-fixtures.js'
import { ADMIN, app, installedAddon, release, sessionFor, mockAddons } from './addons-fixtures.js'

// Long values must stay inside their box: a trusted publisher with a very long
// fingerprint, issuer and repository, an update button with a 200 character
// tag, and the Development build notice in the light theme. Set UI_SHOTS_DIR
// to also write screenshots.

const shots = process.env.UI_SHOTS_DIR
const LONG_TAG = `v2.0.0-${'rc'.repeat(97)}`
const PHONE = { width: 390, height: 844 }
const DESKTOP = { width: 1280, height: 900 }
const THEMES = ['dark', 'light']

async function shoot(page, name, locator) {
  if (!shots) return
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.waitForTimeout(300)
  const path = `${shots}/${name}.png`
  if (locator) await locator.screenshot({ path })
  else await page.screenshot({ path, fullPage: true })
}

async function theme(page, value) {
  await page.addInitScript((v) => { try { localStorage.setItem('localai-theme', v) } catch { /* private window */ } }, value)
}

const inside = (inner, outer, slack = 0.5) => inner.x >= outer.x - slack && inner.x + inner.width <= outer.x + outer.width + slack

// ---- Trusted publishers ----------------------------------------------------

const publisher = {
  id: '1'.repeat(32), label: 'Build team with a display name that is rather long for a phone',
  issuer: `https://issuer.example/${'path-segment/'.repeat(14)}`,
  identity: `https://github.com/example/${'workflow-name-'.repeat(10)}.yml@refs/heads/main`,
  repositories: [`registry.example/team/${'very-long-repository-name-'.repeat(8)}`, 'registry.example/team/other'],
  fingerprint: 'a4'.repeat(32),
}

async function publishersPage(page, publishers) {
  await page.route('**/api/**', route => route.fulfill({ json: {} }))
  await page.route('**/api/features', route => route.fulfill({ json: { addons: true, addon_navigation: true } }))
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor({ ...ADMIN, browserSession: true }, { addons: true }) }))
  await page.route('**/api/addons/trusted-publishers**', route => route.fulfill({ json: { revision: 3, publishers } }))
}

for (const mode of THEMES) {
  for (const [device, size] of [['phone', PHONE], ['desktop', DESKTOP]]) {
    test(`trusted publishers stay inside the page, ${device}, ${mode}`, async ({ page }) => {
      await theme(page, mode)
      await page.setViewportSize(size)
      await publishersPage(page, [publisher, { ...publisher, id: '2'.repeat(32), label: 'Release team', repositories: ['registry.example/team/app'] }])
      await page.goto('/app/addons?tab=access')
      const section = page.getByRole('region', { name: 'Trusted publishers' })
      await expect(section.locator('article')).toHaveCount(2)
      const box = await section.boundingBox()
      expect(box.x + box.width).toBeLessThanOrEqual(size.width + 0.5)
      for (const dd of await section.locator('dd').all()) {
        const b = await dd.boundingBox()
        expect(inside(b, box)).toBe(true)
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      // The values are in monospace, the entries are separated by a hairline.
      const family = (field) => section.locator(`article >> nth=0 >> [data-field="${field}"] dd`).evaluate(el => getComputedStyle(el).fontFamily)
      for (const f of ['fingerprint', 'issuer', 'identity']) expect(await family(f)).toMatch(/mono|Mono|courier/i)
      expect(await section.locator('article').nth(1).evaluate(el => getComputedStyle(el).borderTopWidth)).toBe('1px')
      await section.scrollIntoViewIfNeeded()
      await shoot(page, `publishers-${device}-${mode}`, section)
      // The enrolment form stays inside too.
      await section.getByRole('button', { name: 'Add trusted publisher', exact: true }).click()
      await section.getByLabel('Exact OCI repositories').fill(publisher.repositories.join('\n'))
      await section.getByLabel('Exact OIDC issuer').fill(publisher.issuer)
      const form = await section.locator('fieldset').boundingBox()
      expect(inside(form, box)).toBe(true)
      for (const field of await section.locator('fieldset input, fieldset textarea').all()) expect(inside(await field.boundingBox(), form)).toBe(true)
      await shoot(page, `publishers-form-${device}-${mode}`, section)
    })
  }
}

// ---- Host access: the rows near the publishers -----------------------------

test('the blanket holders and the revoke button are styled in host access', async ({ page }) => {
  await publishersPage(page, [publisher])
  const op = (name, source) => ({ name, title: name, text: name, risk: 'changes data', status: 'allowed', source })
  const overview = {
    revision: 3, locked: false, blanket: { mode: 'official', includeOptional: false, setBy: 'ui', revision: 2 }, floor: { source: 'file', addons: [] }, deny: { file: {}, ui: {} },
    addons: [{ id: 'tables', title: 'Tables', version: '1.0.0', state: 'running', sourceId: 'main', requested: { required: ['events.emit'], optional: [] }, ops: [op('events.emit', 'blanket')], noLongerRequested: [] }],
  }
  await page.route(/\/api\/addons\/host-grants(\?.*)?$/, route => route.fulfill({ json: overview }))
  await page.setViewportSize(PHONE)
  await page.goto('/app/addons?tab=access')
  const held = page.getByTestId('blanket-held')
  await expect(held).toBeVisible()
  const rule = held.locator('.ha-rule').first()
  expect(await rule.evaluate(el => getComputedStyle(el).display)).toBe('flex')
  expect(await held.getByTestId('blanket-revoke-all').evaluate(el => el.classList.contains('dk-btn'))).toBe(true)
  const box = await held.boundingBox()
  expect(box.x + box.width).toBeLessThanOrEqual(PHONE.width + 0.5)
  await shoot(page, 'host-access-blanket-phone-dark', page.getByTestId('host-blanket'))
})

// ---- Long update tags ------------------------------------------------------

async function updateScene(page) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN, { addons: true }) }))
  const admin = { canStart: false, canStop: true, managementUrl: '/app/addons?manage=notes' }
  return mockAddons(page, {
    apps: [app({ id: 'notes', title: 'Notes', update: 'update-pending', admin, icon: undefined, mainPage: undefined })],
    installed: [installedAddon({ id: 'notes', title: 'Notes', icon: undefined, mainPage: undefined, update: { available: true, state: 'update-available', version: LONG_TAG, digest: `sha256:${'b'.repeat(64)}`, checkedAt: '2026-10-01T00:00:00Z' } })],
    releases: [release('notes', { name: 'Notes', version: LONG_TAG })],
  })
}

for (const mode of THEMES) {
  for (const [device, size] of [['phone', PHONE], ['desktop', DESKTOP]]) {
    test(`a 200 character update tag stays inside the Find tile, ${device}, ${mode}`, async ({ page }) => {
      await theme(page, mode)
      await page.setViewportSize(size)
      await updateScene(page)
      await page.goto('/app/addons?tab=browse')
      const tile = page.locator('[data-addon="notes"]')
      const button = tile.getByTestId('update-upgrade-card')
      await expect(button).toBeVisible()
      const t = await tile.boundingBox()
      const b = await button.boundingBox()
      expect(inside(b, t)).toBe(true)
      expect(b.width).toBeLessThanOrEqual(16 * 16 + 1)
      expect(await button.getAttribute('title')).toContain(LONG_TAG)
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await shoot(page, `find-tile-${device}-${mode}`, tile)
      // The details sheet keeps the full value and wraps it.
      await tile.getByTestId('entry-details').click()
      const version = page.getByTestId('details-version')
      await expect(version).toHaveText(LONG_TAG)
      const sheet = await page.getByTestId('entry-sheet').boundingBox()
      expect(inside(await version.boundingBox(), sheet)).toBe(true)
      await shoot(page, `find-sheet-${device}-${mode}`)
    })
  }
}

test('the Installed list and table keep a long update tag inside the row', async ({ page }) => {
  await page.setViewportSize(PHONE)
  await updateScene(page)
  await page.goto('/app/addons')
  const tile = page.locator('[data-testid="addon-tile"][data-app="notes"]')
  await expect(tile.getByTestId('update-chip')).toBeVisible()
  expect(inside(await tile.getByTestId('update-chip').boundingBox(), await tile.boundingBox())).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await shoot(page, 'installed-list-phone-dark', tile)
  await page.setViewportSize(DESKTOP)
  await page.evaluate(() => localStorage.setItem('localai.addons.view', 'table'))
  await page.reload()
  const table = page.getByTestId('addons-table')
  await expect(table).toBeVisible()
  const row = page.locator('[data-testid="addon-row"][data-app="notes"]')
  expect(inside(await row.boundingBox(), await table.boundingBox())).toBe(true)
  // The table itself fits its container, and the chip is cut at its cap.
  expect(await table.evaluate(el => el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().right <= window.innerWidth + 1)).toBe(true)
  expect((await row.getByTestId('update-chip').boundingBox()).width).toBeLessThanOrEqual(16 * 16 + 1)
  const chip = row.getByTestId('update-chip')
  expect(inside(await chip.boundingBox(), await row.boundingBox())).toBe(true)
  await shoot(page, 'installed-table-desktop-dark', table)
})

// ---- Development build -----------------------------------------------------

for (const mode of THEMES) {
  test(`the Development build notice is not black and is readable, ${mode}`, async ({ page }) => {
    await theme(page, mode)
    await page.setViewportSize(DESKTOP)
    await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN, { addons: true }) }))
    await mockAddons(page, {
      apps: [app({ id: 'notes', title: 'Notes', icon: undefined, mainPage: undefined, version: '0.0.0-development', admin: { canStart: false, canStop: true, managementUrl: '/app/addons?manage=notes' } })],
      installed: [installedAddon({ id: 'notes', title: 'Notes', icon: undefined, mainPage: undefined, version: '0.0.0-development' })],
    })
    await page.goto('/app/addons')
    const dev = page.locator('[data-testid="addon-tile"][data-app="notes"] .ao-dev')
    await expect(dev).toHaveText('Development build')
    const [bg, fg] = await dev.evaluate(el => [getComputedStyle(el).backgroundColor, getComputedStyle(el).color])
    const rgb = (c) => c.match(/[\d.]+/g).slice(0, 3).map(Number)
    const lum = (c) => { const [r, g, b] = rgb(c).map(v => { const s = v / 255; return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4 }); return 0.2126 * r + 0.7152 * g + 0.0722 * b }
    expect(bg).not.toBe('rgba(0, 0, 0, 0)')
    // The chip sits on the canvas: read its contrast against the canvas under the wash.
    const canvas = await page.evaluate(() => getComputedStyle(document.body).backgroundColor)
    if (mode === 'light') expect(lum(bg)).toBeGreaterThan(0.5)
    const ratio = (a, b) => (Math.max(lum(a), lum(b)) + 0.05) / (Math.min(lum(a), lum(b)) + 0.05)
    expect(ratio(fg, bg === 'rgba(0, 0, 0, 0)' ? canvas : bg)).toBeGreaterThan(3)
    await shoot(page, `dev-build-${mode}`, dev.locator('xpath=ancestor::*[@data-testid="addon-tile"]'))
  })
}
