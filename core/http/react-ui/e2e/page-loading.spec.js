// SPDX-License-Identifier: MIT
import { test, expect } from './coverage-fixtures.js'

test('a slow page ripples from the viewport centre until its data arrives', async ({ page }) => {
  let respond
  const chats = new Promise(resolve => { respond = resolve })
  await page.route('**/api/chats?*origin=person*', async route => {
    await chats
    await route.fulfill({ json: { conversations: [] } })
  })
  await page.goto('/app/chats/all')
  const ripple = page.locator('main .page-loading__ripple')
  await expect(ripple).toBeVisible({ timeout: 15_000 })
  await expect(ripple).toHaveCSS('pointer-events', 'none')
  for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport)
    // The overlay covers the page: all of the window but the scrollbar's room,
    // which is kept at desktop widths.
    await expect.poll(async () => {
      const usable = await page.evaluate(() => document.body.clientWidth)
      const box = await ripple.boundingBox()
      return { x: box.x, y: box.y, width: box.width - usable, height: box.height }
    }).toEqual({ x: 0, y: 0, width: 0, height: viewport.height })
    const diameter = await ripple.evaluate(el => parseFloat(getComputedStyle(el, '::before').width))
    const width = await page.evaluate(() => document.body.clientWidth)
    expect(diameter).toBeCloseTo(Math.hypot(width, viewport.height), 0)
  }
  const waves = await ripple.evaluate(el => ['::before', '::after'].map(part => {
    const style = getComputedStyle(el, part)
    return [style.animationName, style.animationDelay]
  }))
  expect(waves).toEqual([['page-ripple', '0s'], ['page-ripple', '2.3s']])
  respond()
  await expect(ripple).toHaveCount(0)
})

test('a slow session check is static with reduced motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  let respond
  const session = new Promise(resolve => { respond = resolve })
  await page.route('**/api/auth/status', async route => {
    await session
    await route.fulfill({ json: { authEnabled: false } })
  })
  await page.goto('/app')
  const ripple = page.locator('.app-shell-fallback .page-loading__ripple')
  await expect(ripple).toBeVisible({ timeout: 15_000 })
  expect(await ripple.evaluate(el => el.getAnimations({ subtree: true }).length)).toBe(0)
  respond()
  await expect(ripple).toHaveCount(0)
})

test('the loading preview keeps the sidebar usable until navigation', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto('/app/ui-catalog')
  await page.getByRole('link', { name: 'Preview with sidebar' }).click()
  await expect(page).toHaveURL(/\/app\/ui-catalog\/loading$/)
  const ripple = page.locator('main .page-loading__ripple')
  await expect(ripple).toBeVisible()
  const wave = () => ripple.evaluate(el => {
    const style = getComputedStyle(el, '::before')
    return { mask: style.maskImage, background: style.backgroundImage, color: style.color }
  })
  const initial = await wave()
  expect(initial.mask).toBe('none')
  expect(initial.background).toContain('radial-gradient')
  await page.locator('.sidebar-footer > .theme-toggle').click()
  await expect.poll(async () => (await wave()).color).not.toBe(initial.color)
  await page.locator('#app-sidebar a[href="/app"]').first().click()
  await expect(page.getByTestId('home-input')).toBeVisible()
  await expect(ripple).toHaveCount(0)
})
