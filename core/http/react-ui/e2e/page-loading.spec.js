// SPDX-License-Identifier: MIT
import { test, expect } from './coverage-fixtures.js'

test('the browser asks first, then LocalAI thinks and responds while the list is pending', async ({ page }) => {
  let connect, respond
  const session = new Promise(resolve => { connect = resolve })
  const chats = new Promise(resolve => { respond = resolve })
  await page.route('**/api/auth/status', async route => {
    await session
    await route.fulfill({ json: { authEnabled: false } })
  })
  await page.route('**/api/chats?*origin=person*', async route => {
    await chats
    await route.fulfill({ json: { conversations: [] } })
  })
  await page.goto('/app/chats/all')
  const drawing = page.locator('.page-loading .request-map').first()
  await expect(drawing).toHaveAttribute('data-phase', 'connecting', { timeout: 15_000 })
  await expect(drawing.locator('.request-map__server > rect')).toHaveCSS('fill', 'none')
  await expect(drawing.locator('.request-map__ask')).toHaveCSS('animation-name', /pulse/)
  await expect(drawing.locator('.request-map__reply')).toHaveCount(0)
  connect()
  await expect(drawing).toHaveAttribute('data-phase', 'waiting', { timeout: 15_000 })
  await expect(drawing.locator('.request-map__server > rect')).not.toHaveCSS('fill', 'none')
  for (const part of ['think', 'reply']) {
    await expect(drawing.locator(`.request-map__${part}`)).toHaveCSS('animation-name', /pulse/)
  }
  await expect.poll(() => drawing.locator('.request-map__reply').evaluate(el => Number(getComputedStyle(el).opacity))).toBeGreaterThan(0)
  await page.evaluate(() => {
    const observer = new MutationObserver(() => {
      const server = document.querySelector('.request-map--leaving .request-map__server')
      if (!server) return
      window.serverOpacityOnExit = getComputedStyle(server).opacity
      observer.disconnect()
    })
    observer.observe(document.body, { childList: true })
  })
  respond()
  await expect(page.locator('.request-map')).toHaveCount(0)
  expect(await page.evaluate(() => window.serverOpacityOnExit)).toBe('1')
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
  const drawing = page.locator('.app-shell-fallback .request-map')
  await expect(drawing).toBeVisible({ timeout: 15_000 })
  expect(await drawing.evaluate(el => el.getAnimations({ subtree: true }).length)).toBe(0)
  respond()
  await expect(drawing).toHaveCount(0)
  await expect(page.locator('.request-map--leaving')).toHaveCount(0)
})
