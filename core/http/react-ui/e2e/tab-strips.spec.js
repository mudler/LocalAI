import { test, expect } from './coverage-fixtures.js'
import { mockAccess } from './access-fixtures.js'
import { mockSwarm } from './swarm-fixtures.js'
import { mockOriginChats, PERSON } from './chats-origin.js'

// A strip of tabs or segments scrolls sideways, which makes it a scroll
// container on both axes. Anything that reaches 1px below it draws a vertical
// scrollbar, and anything drawn outside it is clipped.

const json = body => r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

async function mockNode(page) {
  await page.route('**/api/nodes/n1', json({ id: 'n1', name: 'alpha', node_type: 'backend', address: 'worker.example:50051', status: 'healthy' }))
  await page.route('**/api/nodes/n1/models', json([]))
  await page.route('**/api/nodes/n1/backends', json([{ name: 'llama-cpp', is_system: true, installed_at: '2026-06-01T00:00:00Z' }]))
}

const mockHistory = page => mockOriginChats(page, { person: Array.from({ length: 200 }, (_, i) => ({ ...PERSON[0], id: `p${i}` })) })

// How far a strip overflows, on each axis.
const overflow = strip => strip.evaluate(el => ({ x: el.scrollWidth - el.clientWidth, y: el.scrollHeight - el.clientHeight }))

// How far the focus ring and the underline of the focused tab reach past the
// box the strip clips to. Zero or less means nothing is cut.
const cut = strip => strip.evaluate(el => {
  const tab = document.activeElement
  const box = el.getBoundingClientRect()
  const style = getComputedStyle(el)
  const top = box.top + parseFloat(style.borderTopWidth)
  const left = box.left + parseFloat(style.borderLeftWidth)
  const t = tab.getBoundingClientRect()
  const own = getComputedStyle(tab)
  const ring = parseFloat(own.outlineOffset) + parseFloat(own.outlineWidth)
  const after = getComputedStyle(tab, '::after')
  const underline = after.content === 'none' ? 0 : -parseFloat(after.bottom)
  return {
    focused: tab.matches(':focus-visible') && own.outlineStyle !== 'none',
    ring: Math.max(top - (t.top - ring), (t.bottom + ring) - (top + el.clientHeight), left - (t.left - ring)),
    underline: t.bottom + underline - (top + el.clientHeight),
  }
})

// The underline tabs of the kit, on the pages where the scrollbars were seen.
const pages = [
  { name: 'account', url: '/app/account', mock: mockAccess },
  { name: 'worker detail', url: '/app/nodes/n1', mock: mockNode },
  { name: 'chat history', url: '/app/chats/all', mock: mockHistory },
]

for (const p of pages) {
  for (const width of [1280, 390]) {
    test(`${p.name} tabs at ${width}px have no vertical overflow and clip nothing`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 })
      await p.mock(page)
      await page.goto(p.url)
      const list = page.getByRole('main').getByRole('tablist').first()
      await expect(list).toBeVisible({ timeout: 15_000 })

      // Move with the keyboard and back, so the first tab shows its focus ring.
      const first = list.getByRole('tab').first()
      await first.focus()
      await page.keyboard.press('ArrowRight')
      await expect(list.getByRole('tab').nth(1)).toHaveAttribute('aria-selected', 'true')
      await page.keyboard.press('ArrowLeft')
      await expect(first).toHaveAttribute('aria-selected', 'true')
      await expect(first).toBeFocused()

      expect((await overflow(list)).y).toBe(0)
      const c = await cut(list)
      expect(c.focused).toBe(true)
      expect(c.ring).toBeLessThanOrEqual(0.5)
      expect(c.underline).toBeLessThanOrEqual(0.5)

      // The last tab stays reachable, by scrolling sideways if need be.
      await list.evaluate(el => { el.scrollLeft = el.scrollWidth })
      const hidden = await list.evaluate(el => el.querySelector('[role="tab"]:last-of-type').getBoundingClientRect().right - el.getBoundingClientRect().right)
      expect(hidden).toBeLessThanOrEqual(0.5)
    })
  }
}

// One page for every other style of strip. A narrow screen makes them scroll
// sideways where they can.
const styles = [
  { name: 'strip of links (kit classes)', url: '/app/scheduling', mock: mockSwarm, strips: '[data-testid="placement-views"]' },
  { name: 'agent views', url: '/app/agents', strips: '.ag-views' },
  { name: 'pill tabs and segmented controls', url: '/app/ui-catalog', strips: '.dk-segmented, .ui-seg, .dk-tabs' },
  { name: 'segmented buttons (kit classes)', url: '/app/traces', strips: '.dk-segmented' },
  { name: 'hub tab bar', url: '/app/models', strips: '.dk-hubtabs' },
]

for (const s of styles) {
  for (const width of [1280, 390]) {
    test(`${s.name} at ${width}px: no vertical overflow`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 })
      if (s.mock) await s.mock(page)
      await page.goto(s.url)
      const strips = page.locator(s.strips)
      await expect(strips.first()).toBeVisible({ timeout: 15_000 })
      for (const strip of await strips.all()) {
        // A control that wraps instead of scrolling cannot show a scrollbar.
        if (await strip.evaluate(el => getComputedStyle(el).overflowY === 'visible')) continue
        expect((await overflow(strip)).y).toBe(0)
      }
    })
  }
}

for (const width of [1280, 390]) {
  test(`page dock tabs at ${width}px: no vertical overflow`, async ({ page, request }) => {
    const { id } = await (await request.post('/api/chats', { data: { model: 'mock-model' } })).json()
    const tabs = ['a', 'b', 'c', 'd'].map(n => ({ page: `board-${n}` }))
    expect((await request.put(`/api/chats/${id}/dock`, { data: { open: true, active: 0, width: 480, tabs } })).ok()).toBeTruthy()
    await page.setViewportSize({ width, height: 800 })
    await page.goto(`/app/chats/${id}`)
    const list = page.getByTestId('page-dock').getByRole('tablist')
    await expect(list).toBeVisible({ timeout: 15_000 })
    expect((await overflow(list)).y).toBe(0)
    await request.delete(`/api/chats/${id}`)
  })
}
