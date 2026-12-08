import { test, expect } from './coverage-fixtures.js'
import { noWellKnown } from './home-fixtures.js'

// The sidebar has one row height and one gap: the top rows, each group, the
// recent chats with their project headings, the group at the bottom and the
// footer. The account icon sits in the nav icon column at the size of the
// other icons.

const ROW = 32
const GAP = 2
// A group heading: its text with the space above and below it.
const HEADING = 34

const chat = (id, title) => ({ id, title, model: 'm', kind: 'chat', created: '2026-01-01T10:00:00Z', updated: '2026-01-01T10:00:00Z' })

async function prepare(page) {
  // Other specs write the shared user's nav.json and chats.
  await noWellKnown(page, 'nav', 'ui')
  await page.route(/\/api\/chats(\?.*)?$/, (route) => route.fulfill({
    json: { conversations: [chat('a', 'First chat'), chat('b', 'Second chat')], persistent: true, files: true },
  }))
}

// Boxes of the rows of each block of adjacent rows, top to bottom.
const blocks = (page) => page.evaluate(() => {
  const box = (el) => { const r = el.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, height: r.height } }
  const rows = (root, sel) => [...root.querySelectorAll(sel)].filter((e) => e.getClientRects().length).map(box)
  const side = document.querySelector('#app-sidebar')
  const out = {}
  const sections = [...side.querySelectorAll('.sidebar-nav:not(.sidebar-nav--pinned) > .sidebar-section:not(.sidebar-chats)')]
  out.top = rows(sections[0], '.nav-item')
  sections.slice(1).forEach((s, i) => { out[`group${i}`] = rows(s, '.nav-item') })
  const recent = side.querySelector('[data-testid="sidebar-chats"]')
  if (recent) out.recent = rows(recent, 'h3, .nav-item')
  out.bottom = rows(side, '.sidebar-nav--pinned .nav-item, .nav-inbox-block .nav-item')
  return out
})

const iconBox = (page, sel) => page.locator(sel).first().evaluate((el) => {
  const r = el.getBoundingClientRect()
  return { centre: r.x + r.width / 2, width: r.width, height: r.height }
})

async function expectRhythm(page) {
  const all = await blocks(page)
  expect(all.top.length).toBeGreaterThanOrEqual(1)
  expect(all.bottom.length).toBeGreaterThanOrEqual(2)
  for (const [name, list] of Object.entries(all)) {
    list.forEach((row, i) => {
      expect(row.height, `${name} row ${i} height`).toBeCloseTo(ROW, 0)
      if (i > 0) expect(row.top - list[i - 1].bottom, `${name} gap before row ${i}`).toBeCloseTo(GAP, 0)
    })
  }
  for (const sel of ['.sidebar-user-link', '.theme-toggle']) {
    expect((await page.locator(sel).first().boundingBox()).height, sel).toBeCloseTo(ROW, 0)
  }
}

async function expectAccountOnColumn(page) {
  const nav = await iconBox(page, '#app-sidebar .sidebar-nav .nav-icon')
  const account = await iconBox(page, '.sidebar-user-avatar, .sidebar-user-avatar-icon')
  expect(Math.abs(account.centre - nav.centre), `account ${account.centre} nav ${nav.centre}`).toBeLessThanOrEqual(1)
  expect(account.width).toBeLessThanOrEqual(20)
  expect(account.height).toBeLessThanOrEqual(20)
}

for (const collapsed of [false, true]) {
  test.describe(collapsed ? 'sidebar rhythm, collapsed' : 'sidebar rhythm', () => {
    test.beforeEach(async ({ page }) => {
      await page.setViewportSize({ width: 1280, height: 900 })
      await page.addInitScript((c) => localStorage.setItem('localai_sidebar_collapsed', String(c)), collapsed)
      await prepare(page)
    })

    test('one row height, one gap, and the account icon on the column', async ({ page }) => {
      await page.goto('/app')
      await expect(page.getByTestId('sidebar-all-chats')).toBeVisible({ timeout: 15_000 })
      if (!collapsed) await expect(page.getByTestId('sidebar-chat')).toHaveCount(2)
      await page.waitForTimeout(600)
      await expectRhythm(page)
      await expectAccountOnColumn(page)
      if (!collapsed) {
        // Every group heading takes the same space, Recent included.
        const heads = await page.evaluate(() => [...document.querySelectorAll('#app-sidebar .sidebar-section:not(.sidebar-chats) > .sidebar-section-title, #app-sidebar .sidebar-chats__head')].map((e) => e.getBoundingClientRect().height))
        expect(heads.length).toBeGreaterThanOrEqual(3)
        for (const h of heads) expect(Math.abs(h - heads[0])).toBeLessThanOrEqual(1)
        // A project heading sits on the column of the chat titles.
        const heading = await page.locator('.sidebar-chats h3').first().evaluate((el) => el.getBoundingClientRect().x + parseFloat(getComputedStyle(el).paddingLeft))
        const title = await page.getByTestId('sidebar-chat').first().locator('.nav-label').boundingBox()
        expect(Math.abs(heading - title.x)).toBeLessThanOrEqual(1)
      }
    })

    test('the Administration sidebar has the same rhythm and the account icon on its column', async ({ page }) => {
      await page.goto('/app/settings')
      await expect(page.locator('.admin-header')).toBeVisible({ timeout: 15_000 })
      await page.waitForTimeout(600)
      const seen = await page.evaluate(() => {
        const side = document.querySelector('#app-sidebar')
        const box = (el) => { const r = el.getBoundingClientRect(); return { top: r.top, bottom: r.bottom, height: r.height, name: el.textContent.trim().slice(0, 20) } }
        const shown = (root, sel) => [...root.querySelectorAll(sel)].filter((e) => e.getClientRects().length)
        const groups = shown(side, '.admin-group').map((g) => shown(g, '.nav-item').map(box)).filter((rows) => rows.length)
        // The Administration title is a row, directly above the first group.
        const title = side.querySelector('.admin-nav__title')
        groups[0] = [box(title), ...groups[0]]
        return {
          groups,
          back: box(side.querySelector('.admin-back')),
          headings: shown(side, '.admin-group > .sidebar-section-title').map(box),
        }
      })
      for (const rows of seen.groups) {
        rows.forEach((row, i) => {
          expect(row.height, `${row.name} height`).toBeCloseTo(ROW, 0)
          if (i > 0) expect(row.top - rows[i - 1].bottom, `gap before ${row.name}`).toBeCloseTo(GAP, 0)
        })
      }
      expect(seen.back.height).toBeCloseTo(ROW, 0)
      // The list starts right under the search, also in the icon rail.
      const under = await page.evaluate(() => document.querySelector('.admin-nav__title').getBoundingClientRect().top - document.querySelector('.admin-search-row').getBoundingClientRect().bottom)
      expect(under).toBeLessThanOrEqual(16)
      if (!collapsed) expect(seen.headings.length).toBeGreaterThanOrEqual(2)
      for (const h of seen.headings) expect(Math.abs(h.height - HEADING), `${h.name} heading ${h.height}`).toBeLessThanOrEqual(1)
      for (const sel of ['.sidebar-user-link', '.theme-toggle']) {
        expect((await page.locator(sel).first().boundingBox()).height, sel).toBeCloseTo(ROW, 0)
      }
      await expectAccountOnColumn(page)
    })
  })
}
