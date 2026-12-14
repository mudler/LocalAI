import { test, expect } from './coverage-fixtures.js'
import { noWellKnown } from './home-fixtures.js'

// A chat that runs in the background shows a busy mark in the sidebar. The
// mark must go when the turn ends, with no click on that chat: the turn can
// end while another page is open, and no event reaches the sidebar then.

const chat = (id, title, running) => ({
  id, title, model: 'm', kind: 'chat', running,
  created: '2026-01-01T10:00:00Z', updated: '2026-01-01T10:00:00Z',
})

// The server's list: `state.running` names the chats that still run.
async function serveList(page, state) {
  await noWellKnown(page, 'nav', 'ui')
  await page.route(/\/api\/chats(\?.*)?$/, (route) => {
    const origin = new URL(route.request().url()).searchParams.get('origin')
    const rows = origin === 'automated'
      ? []
      : [chat('a', 'Background chat', state.running.has('a')), chat('b', 'Idle chat', false)]
    return route.fulfill({ json: { conversations: rows, persistent: true, files: true } })
  })
}

const busy = (page, title) => page.getByTestId('sidebar-chat').filter({ hasText: title }).locator('.nav-chat__busy')

test.describe('sidebar busy mark of a background chat', () => {
  test.beforeEach(async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 })
  })

  test('goes away when the turn ends, without opening the chat', async ({ page }, info) => {
    const state = { running: new Set(['a']) }
    await serveList(page, state)
    await page.goto('/app')
    await expect(page.getByTestId('sidebar-chat')).toHaveCount(2, { timeout: 15_000 })
    await expect(busy(page, 'Background chat')).toBeVisible()
    await expect(busy(page, 'Idle chat')).toHaveCount(0)
    if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/${process.env.SHOT_TAG || 'run'}-1-running.png`, clip: { x: 0, y: 0, width: 360, height: 600 } })

    // The turn ends on the server; the page stays where it is.
    state.running.delete('a')
    await expect.soft(busy(page, 'Background chat')).toHaveCount(0, { timeout: 12_000 })
    if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/${process.env.SHOT_TAG || 'run'}-2-ended.png`, clip: { x: 0, y: 0, width: 360, height: 600 } })
    info.annotations.push({ type: 'checked', description: 'no navigation to the chat' })
  })

  test('stays while the turn runs', async ({ page }) => {
    const state = { running: new Set(['a']) }
    await serveList(page, state)
    await page.goto('/app')
    await expect(busy(page, 'Background chat')).toBeVisible({ timeout: 15_000 })
    await page.waitForTimeout(5000)
    await expect(busy(page, 'Background chat')).toBeVisible()
  })
})
