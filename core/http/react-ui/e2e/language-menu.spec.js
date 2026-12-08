import { test, expect } from './coverage-fixtures.js'
import { noWellKnown } from './home-fixtures.js'

// The language menu of the sidebar footer opens above everything else and its
// items can be clicked: in the wide sidebar, the icon rail, the phone drawer,
// and the sidebar of Administration.

const sidebar = (page) => page.locator('#app-sidebar')

async function chooseItalian(page) {
  const trigger = sidebar(page).getByRole('button', { name: 'Change language' })
  await trigger.click()
  const menu = page.getByRole('listbox', { name: 'Change language' })
  await expect(menu).toBeVisible()
  // The menu is on top: the element at the middle of each item is the item.
  const covered = await menu.getByRole('option').evaluateAll((items) => items.filter((el) => {
    const r = el.getBoundingClientRect()
    const hit = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)
    return !el.contains(hit)
  }).length)
  expect(covered).toBe(0)
  // The whole menu is on the screen.
  const box = await menu.boundingBox()
  const view = page.viewportSize()
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.y).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(view.width)
  expect(box.y + box.height).toBeLessThanOrEqual(view.height)
  await menu.getByRole('option', { name: /Italiano/ }).click()
  await expect(menu).toHaveCount(0)
  await expect(page.locator('html')).toHaveAttribute('lang', 'it')
}

const wide = { width: 1280, height: 800 }

for (const [name, path, size, collapsed] of [
  ['the wide sidebar', '/app', wide, false],
  ['the icon rail', '/app', wide, true],
  ['the sidebar of Administration', '/app/settings', wide, false],
  ['the icon rail of Administration', '/app/settings', wide, true],
]) {
  test(`the language menu opens over the page and picks a language: ${name}`, async ({ page }) => {
    await noWellKnown(page, 'nav', 'ui')
    await page.setViewportSize(size)
    await page.addInitScript((c) => localStorage.setItem('localai_sidebar_collapsed', String(c)), collapsed)
    await page.goto(path)
    await expect(sidebar(page)).toBeVisible()
    await chooseItalian(page)
  })
}

for (const [name, path] of [['the phone drawer', '/app'], ['the phone drawer of Administration', '/app/settings']]) {
  test(`the language menu opens over the page and picks a language: ${name}`, async ({ page }) => {
    await noWellKnown(page, 'nav', 'ui')
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto(path)
    await page.getByRole('button', { name: /open menu|menu/i }).first().click()
    await expect(sidebar(page)).toBeVisible()
    await chooseItalian(page)
  })
}

test('the language menu closes on Escape and on a click outside it', async ({ page }) => {
  await page.setViewportSize(wide)
  await page.goto('/app')
  const trigger = sidebar(page).getByRole('button', { name: 'Change language' })
  const menu = page.getByRole('listbox', { name: 'Change language' })
  await trigger.click()
  await expect(menu).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(menu).toHaveCount(0)
  await trigger.click()
  await expect(menu).toBeVisible()
  await page.locator('.home-greeting').click()
  await expect(menu).toHaveCount(0)
})
