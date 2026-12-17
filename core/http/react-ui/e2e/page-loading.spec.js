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
    await expect.poll(() => ripple.boundingBox()).toEqual({ x: 0, y: 0, ...viewport })
  }
  const waves = await ripple.evaluate(el => ['::before', '::after'].map(part => {
    const style = getComputedStyle(el, part)
    return [style.animationName, style.animationDelay]
  }))
  expect(waves).toEqual([['page-ripple', '0s'], ['page-ripple', '1.5s']])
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
