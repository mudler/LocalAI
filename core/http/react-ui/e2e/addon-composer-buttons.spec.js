import path from 'node:path'
import { test, expect } from './coverage-fixtures.js'
import { app, mockAddons } from './addons-fixtures.js'
import { packagedApp } from './studio-addon.js'
import { mockOriginChats } from './chats-origin.js'
import { build as buildTables } from '../../../../addons/tables/ui/build.mjs'

let tablesDir
test.beforeAll(async () => { tablesDir = await buildTables() })

// Serve the packaged Tables picker, not a stand-in for the component that
// should open. The apps list uses the normalized action shape sent by the host.
async function openChat(page, { brokenGlyph = false } = {}) {
  await mockOriginChats(page, { automated: [] })
  const tables = packagedApp('tables', { icon: '/api/addons/apps/tables/icon', glyph: '/api/addons/apps/tables/glyph' })
  tables.ui.actions = [{ id: 'select-database', label: 'Select database', placement: 'composer', component: 'SelectDatabase' }]
  const notes = app({ icon: undefined, ui: {
    sdk: tables.ui.sdk, entry: `/api/addons/notes/assets/${'a'.repeat(64)}/notes.js`,
    actions: [
      { id: 'list', label: 'List notes', placement: 'composer', tool: 'list' },
      { id: 'add', label: 'Add note', placement: 'composer', tool: 'add' },
    ],
  } })
  await mockAddons(page, { apps: [tables, notes] })
  for (const [url, file] of [[tables.ui.entry, 'tables.js'], [tables.ui.css[0], 'tables.css']]) {
    await page.route(`**${url}`, route => route.fulfill({ path: path.join(tablesDir, 'ui', file) }))
  }
  await page.route(`**${notes.ui.entry}`, route => route.fulfill({ contentType: 'text/javascript', body: 'export const createAddon = () => ({dispose() {}})' }))
  await page.route(`**${tables.icon}`, route => route.fulfill({ path: path.join(tablesDir, 'ui/icon.png') }))
  await page.route(`**${tables.glyph}`, route => route.fulfill(brokenGlyph
    ? { status: 404, body: '' }
    : { path: path.join(tablesDir, 'ui/glyph.png') }))
  await page.goto('/app/chats/p1')
}

const selectDatabase = 'Tables: Select database'
test('Tables opens its database picker with one click on its branded composer button', async ({ page }) => {
  await openChat(page)
  const tables = page.getByRole('button', { name: selectDatabase, exact: true })
  await expect(tables).toHaveAttribute('title', selectDatabase)
  // The button draws the glyph in the button colour, never the tiled icon.
  const glyph = tables.locator('.ao-glyph')
  await expect(glyph).toHaveAttribute('data-glyph', '/api/addons/apps/tables/glyph')
  await expect(tables.locator('img')).toHaveCount(0)
  const drawn = await glyph.evaluate(el => {
    const s = getComputedStyle(el)
    return { mask: s.maskImage || s.webkitMaskImage, fill: s.backgroundColor, text: getComputedStyle(el.closest('button')).color, width: s.width }
  })
  expect(drawn.mask).toContain('/api/addons/apps/tables/glyph')
  expect(drawn.fill).toBe(drawn.text)
  expect(drawn.width).toBe('18px')
  await expect(page.getByRole('button', { name: 'Add-on actions', exact: true })).toHaveCount(0)
  await tables.click()
  await expect(page.getByTestId('tbl-select-dialog')).toBeVisible()
})

test('contributors keep their own initials and keyboard menus contain only their actions in order', async ({ page }) => {
  await openChat(page, { brokenGlyph: true })
  const tables = page.getByRole('button', { name: selectDatabase, exact: true })
  const notes = page.getByRole('button', { name: 'Notes', exact: true })
  await expect(tables).toHaveText('T') // the glyph failed to load: the letter, not the tile
  await expect(tables.locator('img')).toHaveCount(0)
  await expect(notes).toHaveText('N') // no glyph declared
  await expect(notes.locator('.ao-icon--mark')).toHaveCount(1)
  await notes.focus()
  await page.keyboard.press('Enter')
  const menu = page.getByRole('menu')
  const items = menu.getByRole('menuitem')
  await expect(items).toHaveText(['List notes', 'Add note'])
  await expect(items.first()).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(items.last()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(menu).toHaveCount(0)
  await expect(notes).toBeFocused()
})
