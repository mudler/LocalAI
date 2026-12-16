import { test, expect } from './coverage-fixtures.js'

// The collapsed sidebar is a single icon column. The signed-in avatar sat about
// ten pixels right of it: its link had a zero flex basis, so the icon spilled out
// of the link from the link's left edge instead of being centred in it.

const signedIn = (page) =>
  page.route('**/api/auth/status', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        authEnabled: true,
        staticApiKeyRequired: false,
        providers: ['local'],
        user: { id: 'u1', name: 'Admin', role: 'admin', provider: 'local' },
      }),
    })
  )

// The sidebar order is the user's nav.json, which other specs write on the
// shared test server. Each test answers its own: built-in entries and a link
// to an address, which is a button rather than a link and must sit on the same
// column.
const navFile = (page) =>
  page.route('**/api/chats/wellknown/nav', (route) =>
    route.fulfill({
      json: {
        name: 'nav', path: '/LocalAI/nav.json', exists: true, version: 1, rev: 1, valid: true,
        data: { items: [{ id: 'home' }, { type: 'url', url: 'https://localai.io/docs', label: 'Docs' }, { id: 'files' }, { id: 'agents' }, { id: 'models' }] },
      },
    })
  )

// Centre x of every icon in the sidebar, keyed by what it is.
const centres = (page) =>
  page.evaluate(() => {
    const cx = (el) => {
      const b = el.getBoundingClientRect()
      return b.x + b.width / 2
    }
    const one = (sel) => {
      const el = document.querySelector(sel)
      return el ? cx(el) : null
    }
    return {
      nav: [...document.querySelectorAll('.sidebar-nav .nav-icon')].map(cx),
      avatar: one('.sidebar-user-avatar, .sidebar-user-avatar-icon'),
      language: one('.language-switcher-trigger svg'),
      theme: one('.theme-toggle__icon'),
      collapse: one('.sidebar-collapse-btn svg'),
      link: one('.sidebar-nav [data-kind="url"] .nav-icon'),
    }
  })

for (const theme of ['light', 'dark']) {
  test.describe(`sidebar icon column (${theme})`, () => {
    test.beforeEach(async ({ page }) => {
      await page.addInitScript((t) => localStorage.setItem('localai-theme', t), theme)
      await signedIn(page)
      await navFile(page)
    })

    test('collapsed: nav icons, avatar, language, theme and collapse share one centre', async ({ page }) => {
      await page.addInitScript(() => localStorage.setItem('localai_sidebar_collapsed', 'true'))
      await page.goto('/app')
      await expect(page.locator('.sidebar.collapsed')).toBeVisible({ timeout: 15_000 })
      await expect(page.locator('.sidebar-user-avatar, .sidebar-user-avatar-icon')).toBeVisible()
      await expect(page.locator('.sidebar-nav [data-kind="url"]')).toBeVisible()
      // Let the width transition and the icon fonts settle before measuring.
      await page.waitForTimeout(600)
      const c = await centres(page)
      const column = c.nav[0]
      expect(c.nav.length).toBeGreaterThan(3)
      for (const x of c.nav) expect(Math.abs(x - column)).toBeLessThanOrEqual(1)
      for (const key of ['avatar', 'language', 'theme', 'collapse']) {
        expect(c[key], `${key} is rendered`).not.toBeNull()
        expect(Math.abs(c[key] - column), `${key} centre ${c[key]} vs column ${column}`).toBeLessThanOrEqual(1)
      }
    })

    test('tablet rail: the same column holds at 800px wide', async ({ page }) => {
      await page.setViewportSize({ width: 800, height: 900 })
      await page.goto('/app')
      await expect(page.locator('.sidebar-user-avatar, .sidebar-user-avatar-icon')).toBeVisible({ timeout: 15_000 })
      await page.waitForTimeout(600)
      await expect(page.locator('.sidebar-nav [data-kind="url"]')).toBeVisible()
      const c = await centres(page)
      const column = c.nav[0]
      for (const key of ['link', 'avatar', 'language', 'theme']) {
        expect(Math.abs(c[key] - column), `${key} centre ${c[key]} vs column ${column}`).toBeLessThanOrEqual(1)
      }
    })

    test('expanded: the avatar sits on the nav icon column and the footer is one row', async ({ page }) => {
      await page.addInitScript(() => localStorage.setItem('localai_sidebar_collapsed', 'false'))
      await page.goto('/app')
      await expect(page.locator('.sidebar-user-avatar, .sidebar-user-avatar-icon')).toBeVisible({ timeout: 15_000 })
      await page.waitForTimeout(600)
      const c = await centres(page)
      const column = c.nav[0]
      for (const x of c.nav) expect(Math.abs(x - column)).toBeLessThanOrEqual(1)
      expect(Math.abs(c.avatar - column), `avatar centre ${c.avatar} vs column ${column}`).toBeLessThanOrEqual(1)
      const middle = (sel) => page.locator(sel).first().evaluate((el) => { const b = el.getBoundingClientRect(); return b.y + b.height / 2 })
      const row = await middle('.sidebar-user-link')
      for (const sel of ['.language-switcher-trigger', '.theme-toggle']) expect(Math.abs((await middle(sel)) - row)).toBeLessThanOrEqual(1)
    })
  })
}

test('folding the rail keeps the first icon between its two resting positions', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 })
  await navFile(page)
  await page.goto('/app/account')
  await expect(page.getByTestId('account-page')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('#app-sidebar .nav-icon').first()).toBeVisible()
  const travel = await page.evaluate(async () => {
    const icon = document.querySelector('#app-sidebar .nav-icon')
    const button = document.querySelector('.sidebar-collapse-btn')
    const centre = () => {
      const rect = icon.getBoundingClientRect()
      return rect.left + rect.width / 2
    }
    const paths = []
    for (let i = 0; i < 2; i++) {
      const path = [centre()]
      button.click()
      const start = performance.now()
      do {
        await new Promise(resolve => requestAnimationFrame(resolve))
        path.push(centre())
      } while (performance.now() - start < 400)
      paths.push(path)
    }
    return paths
  })
  for (const path of travel) {
    const ends = [path[0], path.at(-1)]
    expect(Math.abs(ends[1] - ends[0])).toBeGreaterThan(1)
    expect(Math.max(...path)).toBeLessThanOrEqual(Math.max(...ends) + 1)
    expect(Math.min(...path)).toBeGreaterThanOrEqual(Math.min(...ends) - 1)
  }
})

test('reduced motion folds the sidebar without animating the page or rows', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto('/app/account')
  await expect(page.getByTestId('account-page')).toBeVisible({ timeout: 15_000 })
  await page.locator('.sidebar-collapse-btn').click()
  await expect(page.locator('.sidebar')).toHaveClass(/collapsed/)
  const moving = await page.evaluate(() => document.getAnimations().some(a =>
    a.effect?.target?.matches('.nav-item, .page-transition, .sidebar') && a.effect.getTiming().duration > 1))
  expect(moving).toBe(false)
})
