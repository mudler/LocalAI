import { test, expect } from './coverage-fixtures.js'

// The theme palettes: picked in Account > Appearance next to the dark or light
// mode, kept in ui.json and in the browser, applied before the first paint, and
// left alone by the header toggle.
//
// ui.json is answered from memory here. All workers share one test user, so a
// palette written to the real file would recolour the pages of other specs.
// The server's check of the key has a test of its own below, and Go specs.

async function fakeUi(page, initial = {}) {
  const file = { data: { ...initial }, version: Object.keys(initial).length ? 1 : 0 }
  const doc = () => ({ name: 'ui', path: '/LocalAI/ui.json', exists: file.version > 0, version: file.version, rev: file.version, data: file.data, valid: true })
  await page.route(/\/api\/chats\/wellknown\/ui(\?.*)?$/, (route) => {
    if (route.request().method() === 'PUT') {
      for (const [k, v] of Object.entries(route.request().postDataJSON().values)) {
        if (v === null) delete file.data[k]
        else file.data[k] = v
      }
      file.version += 1
    }
    return route.fulfill({ json: doc() })
  })
  return file
}
const rootAttr = (page, name) => page.evaluate((n) => document.documentElement.getAttribute(n), name)
const roleOnPage = (page, name) => page.evaluate((n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim(), name)

test('pick a theme, save, reload, and use the toggle inside it', async ({ page }) => {
  const file = await fakeUi(page)
  await page.goto('/app/account?tab=appearance')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('localai')
  const card = page.getByTestId('wk-card-ui')
  const nord = card.getByTestId('wk-palette-nord')
  await expect(card.getByTestId('wk-palette-localai')).toHaveAttribute('aria-checked', 'true')

  // A pick shows at once, and is not kept before the save.
  await nord.click()
  await expect(nord).toHaveAttribute('aria-checked', 'true')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('nord')
  await expect.poll(() => roleOnPage(page, '--dk-canvas')).toBe('#2e3440')
  expect(await page.evaluate(() => localStorage.getItem('localai.palette'))).toBe('localai')

  await card.getByTestId('wk-save-ui').click()
  await expect.poll(() => file.data.palette).toBe('nord')
  await expect.poll(() => page.evaluate(() => localStorage.getItem('localai.palette'))).toBe('nord')

  // The first paint after a reload already has it: the script of index.html
  // runs before the app.
  await page.addInitScript(() => {
    document.addEventListener('DOMContentLoaded', () => { window.__firstPalette = document.documentElement.getAttribute('data-palette') })
  })
  await page.reload()
  expect(await page.evaluate(() => window.__firstPalette)).toBe('nord')
  await expect(page.getByTestId('wk-palette-nord')).toHaveAttribute('aria-checked', 'true')

  // The toggle changes dark and light only.
  await page.getByRole('button', { name: 'Switch to light mode' }).first().click()
  await expect.poll(() => rootAttr(page, 'data-theme')).toBe('light')
  expect(await rootAttr(page, 'data-palette')).toBe('nord')
  await expect.poll(() => roleOnPage(page, '--dk-canvas')).toBe('#eceff4')
  await expect.poll(() => file.data.theme).toBe('light')
  expect(file.data.palette).toBe('nord')
})

test('leaving the tab without saving puts the theme back', async ({ page }) => {
  await fakeUi(page)
  await page.goto('/app/account?tab=appearance')
  await page.getByTestId('wk-palette-dracula').click()
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('dracula')
  await page.getByRole('tab', { name: 'Navigation' }).click()
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('localai')
})

test('the picker is one tab stop and the arrow keys pick', async ({ page }) => {
  await fakeUi(page)
  await page.goto('/app/account?tab=appearance')
  const group = page.getByRole('radiogroup', { name: 'Theme' })
  await expect(group.getByRole('radio')).toHaveCount(11)
  await expect(group.locator('[tabindex="0"]')).toHaveCount(1)
  await group.getByRole('radio', { name: 'LocalAI' }).focus()
  await page.keyboard.press('ArrowRight')
  await expect(group.getByRole('radio', { name: 'Graphite' })).toBeFocused()
  await expect(group.getByRole('radio', { name: 'Graphite' })).toHaveAttribute('aria-checked', 'true')
  await page.keyboard.press('End')
  await expect(group.getByRole('radio', { name: 'Solarized' })).toBeFocused()
  await page.keyboard.press('ArrowRight')
  await expect(group.getByRole('radio', { name: 'LocalAI' })).toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('solarized')
})

test('a palette written in ui.json applies, and the accent is checked against it', async ({ page }) => {
  // Dark teal: readable on a light page, too faint on a dark one.
  await fakeUi(page, { palette: 'paper', theme: 'dark', accent: '#0f766e' })
  await page.goto('/app/account?tab=appearance')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('paper')
  await expect.poll(() => rootAttr(page, 'data-accent-ignored')).toBe('#0f766e')

  // A bright accent reads on the dark page of Black but not on the light page
  // of High contrast: the check follows the palette being edited.
  const card = page.getByTestId('wk-card-ui')
  await card.getByTestId('wk-field-ui-accent').fill('#8a8a8a')
  await card.getByTestId('wk-palette-black').click()
  await expect(card.getByTestId('wk-contrast-ok')).toBeVisible()
  await expect.poll(() => rootAttr(page, 'data-accent-ignored')).toBe(null)
  await card.getByTestId('wk-field-ui-theme').selectOption('light')
  await expect(card.getByTestId('wk-contrast-fail')).toBeVisible()
  await expect.poll(() => rootAttr(page, 'data-accent-ignored')).toBe('#8a8a8a')
})

test('the server refuses an unknown palette, and the browser shows LocalAI for one', async ({ page, request }) => {
  const res = await request.put('/api/chats/wellknown/ui', { data: { values: { palette: 'sepia' } } })
  expect(res.status()).toBe(400)
  await fakeUi(page)
  await page.addInitScript(() => localStorage.setItem('localai.palette', 'sepia'))
  await page.goto('/app')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('localai')
})

test('without the chats the tab keeps the choice in the browser', async ({ page }) => {
  await page.route('**/api/auth/status', (route) => route.fulfill({ json: {
    authEnabled: true, staticApiKeyRequired: false, hasUsers: true, providers: ['local'], registrationMode: 'open',
    user: { id: 'u-nochats', name: 'Sam', role: 'user', permissions: {} }, permissions: {},
  } }))
  await page.goto('/app/account?tab=appearance')
  const card = page.getByTestId('wk-card-browser-ui')
  await card.getByTestId('wk-palette-terminal').click()
  await card.getByTestId('wk-browser-mode-light').click()
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('terminal')
  await expect.poll(() => rootAttr(page, 'data-theme')).toBe('light')
  await page.reload()
  await expect(page.getByTestId('wk-palette-terminal')).toHaveAttribute('aria-checked', 'true')
  expect(await rootAttr(page, 'data-theme')).toBe('light')
  expect(await page.evaluate(() => localStorage.getItem('localai.palette:u-nochats'))).toBe('terminal')
})
