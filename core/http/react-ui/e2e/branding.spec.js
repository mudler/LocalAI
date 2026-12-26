import { test, expect } from './coverage-fixtures.js'
import { mockHome, noWellKnown, setTheme } from './home-fixtures.js'
import { mockRecommended, recommendedAnswer } from './recommended-fixtures.js'

// The product name is drawn with a coloured "AI" and the first-run guide shows
// the llama in its circle, but only for the bundled brand. An operator who
// sets a name or a logo keeps exactly what they set: plain text, their image,
// no mascot.

const CUSTOM_LOGO = '/branding/asset/logo'
const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64" fill="red"/></svg>'

async function brand(page, data) {
  await page.route('**/api/branding', route => route.fulfill({ json: data }))
  await page.route('**/branding/asset/**', route => route.fulfill({ contentType: 'image/svg+xml', body: SVG }))
}
const CUSTOM = { instance_name: 'Acme Brain', logo_url: CUSTOM_LOGO, logo_horizontal_url: '/branding/asset/logo_horizontal', favicon_url: '/branding/asset/favicon' }

async function firstRun(page) {
  await mockHome(page, { loaded: [], models: [], chatModels: [] })
  await mockRecommended(page, recommendedAnswer())
  await page.goto('/app')
  await expect(page.getByTestId('home-first-run')).toBeVisible({ timeout: 15_000 })
}

const mascot = page => page.getByTestId('home-first-run').locator('img[data-pose="circle"]')

test.describe('Branding: the bundled brand', () => {
  for (const theme of ['light', 'dark']) {
    test(`the Home name has a coloured AI in ${theme}`, async ({ page }) => {
      await setTheme(page, theme)
      await brand(page, {})
      await mockHome(page)
      await page.goto('/app')
      const wordmark = page.locator('.home-brand__name')
      await expect(wordmark).toHaveText('LocalAI')
      const ai = wordmark.getByTestId('brand-ai')
      await expect(ai).toHaveText('AI')
      const [aiColour, textColour] = await Promise.all([
        ai.evaluate(el => getComputedStyle(el).color),
        wordmark.evaluate(el => getComputedStyle(el).color),
      ])
      expect(aiColour).not.toBe(textColour)
      expect(aiColour).toBe(theme === 'light' ? 'rgb(0, 91, 105)' : 'rgb(255, 201, 60)')
    })
  }

  test('the first-run guide shows the llama in step 1, decorative, once', async ({ page }) => {
    await brand(page, {})
    await firstRun(page)
    await expect(mascot(page)).toHaveCount(1)
    await expect(mascot(page)).toHaveAttribute('alt', '')
    await expect(mascot(page)).toHaveAttribute('aria-hidden', 'true')
    const step1 = page.locator('.home-step--lead')
    await expect(step1.locator('img[data-pose="circle"]')).toHaveCount(1)
    const box = await mascot(page).boundingBox()
    expect(box.width).toBeCloseTo(104, 0)
  })

  test('the llama stays clear of the step text at 390 px', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await brand(page, {})
    await firstRun(page)
    const img = await mascot(page).boundingBox()
    const title = await page.locator('.home-step--lead > .home-step__main > b').evaluate(el => {
      const r = document.createRange(); r.selectNodeContents(el); const b = r.getBoundingClientRect()
      return { right: b.right }
    })
    expect(img.width).toBeLessThanOrEqual(72)
    expect(title.right).toBeLessThanOrEqual(img.x)
  })

  test('the login panel has a coloured AI', async ({ page }) => {
    await brand(page, {})
    await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, user: null, hasUsers: true, providers: [], registrationMode: 'open', permissions: {} } }))
    await page.goto('/login')
    await expect(page.locator('.lg-brand__name')).toHaveText('LocalAI')
    await expect(page.locator('.lg-brand__name').getByTestId('brand-ai')).toHaveText('AI')
  })
})

test.describe('Branding: an operator-set name and logo', () => {
  test('Home shows the custom logo and the sidebar has none', async ({ page }) => {
    await brand(page, CUSTOM)
    await mockHome(page)
    await page.goto('/app')
    const logo = page.locator('.home-brand__wide')
    await expect(logo).toHaveAttribute('src', /branding\/asset\/logo_horizontal$/)
    await expect(logo).toHaveAttribute('alt', 'Acme Brain')
    await expect(page.locator('.sidebar img')).toHaveCount(0)
    await expect(page.getByTestId('brand-ai')).toHaveCount(0)
    await expect(page.locator('.sidebar')).not.toContainText('LocalAI')
  })

  test('a custom name with the bundled logo is plain text', async ({ page }) => {
    await brand(page, { instance_name: 'Acme Brain' })
    await mockHome(page)
    await page.goto('/app')
    await expect(page.locator('.home-brand__name')).toHaveText('Acme Brain')
    await expect(page.getByTestId('brand-ai')).toHaveCount(0)
  })

  test('the favicon link follows the custom favicon', async ({ page }) => {
    await brand(page, CUSTOM)
    await mockHome(page)
    await page.goto('/app')
    await expect(page.locator("link[rel='icon']")).toHaveAttribute('href', /branding\/asset\/favicon/)
    await expect(page).toHaveTitle('Acme Brain')
  })

  test('the first-run guide has no llama for a custom name', async ({ page }) => {
    await brand(page, { instance_name: 'Acme Brain' })
    await firstRun(page)
    await expect(mascot(page)).toHaveCount(0)
    await expect(page.locator('.home-step--lead')).toHaveCount(0)
  })

  test('the first-run guide has no llama for a custom logo with the bundled name', async ({ page }) => {
    await brand(page, { logo_url: CUSTOM_LOGO })
    await firstRun(page)
    await expect(mascot(page)).toHaveCount(0)
  })

  test('the login panel shows the custom name and logo, without the span', async ({ page }) => {
    await brand(page, CUSTOM)
    await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, user: null, hasUsers: true, providers: [], registrationMode: 'open', permissions: {} } }))
    await page.goto('/login')
    await expect(page.locator('.lg-brand__name')).toHaveText('Acme Brain')
    await expect(page.getByTestId('brand-ai')).toHaveCount(0)
    await expect(page.locator('.lg-brand__logo')).toHaveAttribute('src', /branding\/asset\/logo$/)
  })
})

// The look an add-on sets reaches the browser as the same fields, plus two
// accent colours, which go over the theme of each mode.
const LAYER = { instance_name: 'Example Box', instance_tagline: 'Answers that stay at home', logo_url: '/branding/asset/logo?v=addon-1', favicon_url: '/branding/asset/favicon?v=addon-1', accent_light: '#106b5c', accent_dark: '#4fd1b8' }
const AUTH = { authEnabled: true, staticApiKeyRequired: false, user: null, hasUsers: true, providers: ['local'], registrationMode: 'open', permissions: {} }
const rootAccent = page => page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--dk-accent').trim())

test.describe('Branding: an add-on layer', () => {
  for (const [theme, accent, rgb] of [['light', '#106b5c', 'rgb(16, 107, 92)'], ['dark', '#4fd1b8', 'rgb(79, 209, 184)']]) {
    test(`the login page has the name, logo and accent in ${theme}`, async ({ page }) => {
      await setTheme(page, theme)
      await brand(page, LAYER)
      await page.route('**/api/auth/status', route => route.fulfill({ json: AUTH }))
      await page.goto('/login')
      await expect(page.locator('.lg-brand__name')).toHaveText('Example Box')
      await expect(page.locator('.lg-brand__tagline')).toHaveText('Answers that stay at home')
      await expect(page.locator('.lg-brand__logo')).toHaveAttribute('src', /branding\/asset\/logo\?v=addon-1$/)
      await expect(page.getByTestId('brand-ai')).toHaveCount(0)
      await expect.poll(() => rootAccent(page)).toBe(accent)
      await expect(page.locator('.dk-btn--primary').first()).toHaveCSS('background-color', rgb)
    })

    test(`Home has the name, logo and accent in ${theme}`, async ({ page }) => {
      await setTheme(page, theme)
      // A theme in ui.json wins over the browser copy, and other specs write
      // that file for the user all workers share.
      await noWellKnown(page, 'ui')
      await brand(page, LAYER)
      await mockHome(page)
      await page.goto('/app')
      await expect(page.locator('.home-brand__name')).toHaveText('Example Box')
      await expect(page.locator('.home-brand__mark')).toHaveAttribute('src', /branding\/asset\/logo\?v=addon-1$/)
      await expect(page.getByTestId('brand-ai')).toHaveCount(0)
      await expect.poll(() => rootAccent(page)).toBe(accent)
    })
  }

  test('a value that is not a colour changes no style', async ({ page }) => {
    await setTheme(page, 'light')
    await brand(page, { ...LAYER, accent_light: '#000000;} body { display: none }', accent_dark: 'red' })
    await mockHome(page)
    await page.goto('/app')
    await expect(page.locator('.home-brand__name')).toHaveText('Example Box')
    await expect(page.locator('style[data-brand-accent]')).toHaveCount(0)
  })
})

test.describe('Branding: the product name in sentences', () => {
  // The examples on Home show to a user with no chats who has not made
  // LocalAI theirs yet. The specs share one server user, so both are stubbed.
  test.beforeEach(async ({ page }) => {
    await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [], persistent: true, files: true } }))
    await noWellKnown(page, 'persona', 'user', 'shortcuts', 'home', 'ui')
  })

  test('Home says the custom name', async ({ page }) => {
    await brand(page, LAYER)
    await mockHome(page)
    await page.goto('/app')
    await expect(page.getByText('Make Example Box yours')).toBeVisible()
    await expect(page.locator('main')).not.toContainText('LocalAI')
  })

  test('and does so in another language', async ({ page }) => {
    await brand(page, LAYER)
    await mockHome(page)
    await page.goto('/app?lng=it')
    await expect(page.locator('#wk-ex-title')).toContainText('Example Box')
    await expect(page.locator('#wk-ex-title')).not.toContainText('LocalAI')
  })

  test('the bundled brand still says LocalAI', async ({ page }) => {
    await brand(page, {})
    await mockHome(page)
    await page.goto('/app')
    await expect(page.getByText('Make LocalAI yours')).toBeVisible()
  })
})
