import { test, expect } from './coverage-fixtures.js'

// Theme add-ons in Account > Appearance: a token-only theme (colour roles, no
// code) of an installed add-on shows next to the bundled themes, is picked
// and kept in ui.json (`addonTheme`), and gives way to the bundled theme when
// the add-on is turned off or removed.
//
// ui.json and the apps list are answered from memory. All workers share one
// test user, so a theme written to the real file would recolour other specs.

const winter = {
  schema: 1,
  title: { en: 'Winter cabin', it: "Baita d'inverno" },
  roles: {
    dark: {
      canvas: '#0d1520', card: '#152131', text: '#e6edf5', muted: '#9fb0c3', accent: '#7fb8ff', 'on-accent': '#06111e',
      inset: '#0a1119', hover: '#1d2d42', 'accent-text': '#a9cfff', 'accent-wash': '#1a3050',
    },
  },
}
// Muted text that the theme's own card swallows: the page refuses it.
const faint = { ...winter, title: { en: 'Faint' }, roles: { dark: { ...winter.roles.dark, muted: '#1a2a3c' } } }

const app = (id, theme, enabled = true) => ({ id, name: id, title: theme.title.en, version: '1.0.0', enabled, state: enabled ? 'running' : 'stopped', hasUI: false, generation: 1, tools: [], toolCount: 0, launchMode: 'always', theme })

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

// fakeApps answers the apps list with what `state.apps` holds now.
async function fakeApps(page, apps) {
  const state = { apps }
  // The page asks for the apps only when the server has add-ons on.
  await page.route('**/api/features', async (route) => {
    const res = await route.fetch()
    await route.fulfill({ json: { ...(await res.json()), addons: true } })
  })
  await page.route(/\/api\/addons\/apps(\?.*)?$/, (route) => route.fulfill({ json: { apps: state.apps } }))
  return state
}

const rootAttr = (page, name) => page.evaluate((n) => document.documentElement.getAttribute(n), name)
const roleOnPage = (page, name) => page.evaluate((n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim(), name)
// The apps list is read again when the tab comes back.
const comeBack = (page) => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))

test('a theme add-on is offered, valid ones only, and a pick shows at once', async ({ page }) => {
  await fakeUi(page)
  await fakeApps(page, [app('winter-cabin', winter), app('faint', faint), app('off', winter, false)])
  await page.goto('/app/account?tab=appearance')
  const group = page.getByRole('radiogroup', { name: 'Theme' })
  await expect(group.getByRole('radio')).toHaveCount(12)
  await expect(group.getByTestId('wk-palette-addon-winter-cabin')).toBeVisible()
  await expect(group.getByTestId('wk-palette-addon-faint')).toHaveCount(0)
  await expect(group.getByTestId('wk-palette-addon-off')).toHaveCount(0)
  await group.getByTestId('wk-palette-addon-winter-cabin').click()
  await expect(group.getByTestId('wk-palette-addon-winter-cabin')).toHaveAttribute('aria-checked', 'true')
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')
  await expect.poll(() => roleOnPage(page, '--dk-canvas')).toBe('#0d1520')
  // The page sits on LocalAI, which the theme was checked against.
  expect(await rootAttr(page, 'data-palette')).toBe('localai')
})

test('the pick is kept in ui.json, survives a reload, and a bundled pick replaces it', async ({ page }) => {
  const file = await fakeUi(page, { palette: 'nord', theme: 'dark' })
  await fakeApps(page, [app('winter-cabin', winter)])
  await page.goto('/app/account?tab=appearance')
  const card = page.getByTestId('wk-card-ui')
  await card.getByTestId('wk-palette-addon-winter-cabin').click()
  await card.getByTestId('wk-save-ui').click()
  await expect.poll(() => file.data.addonTheme).toBe('winter-cabin')
  // The bundled palette is the fallback and stays what it was.
  expect(file.data.palette).toBe('nord')

  await page.reload()
  await expect(page.getByTestId('wk-palette-addon-winter-cabin')).toHaveAttribute('aria-checked', 'true')
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')

  await page.getByTestId('wk-palette-dracula').click()
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe(null)
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('dracula')
  await page.getByTestId('wk-card-ui').getByTestId('wk-save-ui').click()
  await expect.poll(() => file.data.addonTheme).toBeUndefined()
  expect(file.data.palette).toBe('dracula')
})

test('leaving the tab without saving puts the saved look back', async ({ page }) => {
  await fakeUi(page)
  await fakeApps(page, [app('winter-cabin', winter)])
  await page.goto('/app/account?tab=appearance')
  await page.getByTestId('wk-palette-addon-winter-cabin').click()
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')
  await page.getByRole('tab', { name: 'Navigation' }).click()
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe(null)
})

test('turning the add-on off or removing it falls back to the bundled theme, and it comes back with the add-on', async ({ page }) => {
  await fakeUi(page, { palette: 'nord', theme: 'dark', addonTheme: 'winter-cabin' })
  const apps = await fakeApps(page, [app('winter-cabin', winter)])
  await page.goto('/app')
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')

  apps.apps = [app('winter-cabin', winter, false)]
  await comeBack(page)
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe(null)
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('nord')
  await expect.poll(() => roleOnPage(page, '--dk-canvas')).toBe('#2e3440')
  await expect(page.locator('#localai-addon-theme')).toHaveCount(0)

  apps.apps = []
  await comeBack(page)
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('nord')

  apps.apps = [app('winter-cabin', winter)]
  await comeBack(page)
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')
})

test('a theme that fails the contrast rule is never drawn, whatever the list says', async ({ page }) => {
  await fakeUi(page, { addonTheme: 'faint' })
  await fakeApps(page, [app('faint', faint)])
  await page.goto('/app')
  await expect.poll(() => rootAttr(page, 'data-palette')).toBe('localai')
  expect(await rootAttr(page, 'data-addon-theme')).toBe(null)
  await expect(page.locator('#localai-addon-theme')).toHaveCount(0)
})

test('the add-on picker is one tab stop and the arrow keys reach the add-on theme', async ({ page }) => {
  await fakeUi(page)
  await fakeApps(page, [app('winter-cabin', winter)])
  await page.goto('/app/account?tab=appearance')
  const group = page.getByRole('radiogroup', { name: 'Theme' })
  await expect(group.locator('[tabindex="0"]')).toHaveCount(1)
  // A click picks, and the arrow keys go on from the pick.
  await group.getByRole('radio', { name: 'Solarized' }).click()
  await page.keyboard.press('ArrowRight')
  await expect(group.getByTestId('wk-palette-addon-winter-cabin')).toBeFocused()
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe('winter-cabin')
  await page.keyboard.press('ArrowRight')
  await expect(group.getByRole('radio', { name: 'LocalAI' })).toBeFocused()
  await expect.poll(() => rootAttr(page, 'data-addon-theme')).toBe(null)
})
