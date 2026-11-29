import { test, expect } from './coverage-fixtures.js'
import { hit, minutesAgo, mockSearch, RECENT, TRIG, TWO_HITS } from './chats-search.js'

const history = page => page.getByTestId('all-chats-page')
const panel = page => page.getByTestId('all-chats-search')
const browseRows = page => page.getByTestId('all-chats-list').getByTestId('chats-row')
const search = page => panel(page).getByRole('combobox', { name: /search all chats/i })
const rows = page => panel(page).getByTestId('chats-row')

function summaries(base, count) {
  return Array.from({ length: count }, (_, i) => ({
    ...base, id: `${base.id}-${i}`, title: `History row ${i}`, updated: minutesAgo(i),
  }))
}

async function mockBrowse(page, mine, automated) {
  await page.route(/\/api\/chats(\?.*)?$/, route => {
    const origin = new URL(route.request().url()).searchParams.get('origin')
    const conversations = origin === 'person' ? mine : origin === 'automated' ? automated : [...mine, ...automated]
    return route.fulfill({ json: { conversations, persistent: true, files: true } })
  })
}

// Inspect the row's actual native scroll owner, not a class name: the personal,
// automated and search lists may have different wrappers. A scrollable app
// shell or document is not a history pane.
function paneState(nodes) {
  const history = nodes[0]?.closest('[data-testid="all-chats-page"]')
  let pane = nodes[0]?.parentElement
  while (pane && pane !== history && history?.contains(pane)) {
    if (/^(auto|scroll|overlay)$/.test(getComputedStyle(pane).overflowY) && pane.scrollHeight > pane.clientHeight) break
    pane = pane.parentElement
  }
  if (!pane || pane === history || !history?.contains(pane)) return null
  const paneY = pane.getBoundingClientRect().top + pane.clientTop
  const top = Math.max(0, paneY), bottom = Math.min(innerHeight, paneY + pane.clientHeight)
  const visible = nodes.filter(node => {
    const rect = node.getBoundingClientRect()
    return rect.bottom > top && rect.top < bottom
  })
  const last = nodes[nodes.length - 1].getBoundingClientRect()
  // Start near the middle of a visible row. elementFromPoint rules out rows
  // hidden by sticky controls (a bounding rect alone isn't sufficient).
  let point = null
  for (const row of visible) {
    const r = row.getBoundingClientRect()
    const x = Math.round(r.x + r.width / 2), y = Math.round((Math.max(top, r.top) + Math.min(bottom, r.bottom)) / 2)
    if (y > top + (bottom - top) / 2 && row.contains(document.elementFromPoint(x, y))) {
      point = { x, y }
      break
    }
  }
  return {
    paneTop: pane.scrollTop, documentTop: document.scrollingElement.scrollTop,
    firstVisibleId: visible[0]?.dataset.browseChat, point,
    lastFullyInside: last.top >= top && last.bottom <= bottom,
  }
}

async function reachLast(page, list, touch) {
  const last = list.last()
  await expect(last).not.toBeInViewport()
  const initial = await list.evaluateAll(paneState)
  expect(initial, 'expected overflowing native pane inside All chats').not.toBeNull()
  const cdp = touch && await page.context().newCDPSession(page)
  let state = initial
  try {
    for (let i = 0; i < 40; i++) {
      state = await list.evaluateAll(paneState) // touch momentum may still be moving the rows
      expect(state.documentTop).toBe(initial.documentTop)
      if (state.lastFullyInside) break
      expect(state.point, 'gesture must start over a row in the pane').toBeTruthy()
      const { x, y } = state.point
      if (touch) {
        const send = (type, touchPoints) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints })
        await send('touchStart', [{ x, y }])
        for (let step = 1; step <= 5; step++) await send('touchMove', [{ x, y: y - 40 * step }])
        await send('touchEnd', [])
      } else {
        await page.mouse.move(x, y)
        await page.mouse.wheel(0, 680)
      }
      // Native input is asynchronous. Observe movement before issuing another
      // gesture; don't focus, click or scroll the target to make it visible.
      const previous = state.paneTop
      await expect.poll(async () => {
        state = await list.evaluateAll(paneState)
        return state.paneTop
      }).toBeGreaterThan(previous)
      expect(state.documentTop, 'document moved during history scrolling').toBe(initial.documentTop)
    }
    expect(state.paneTop).toBeGreaterThan(initial.paneTop)
    await expect(last).toBeInViewport({ ratio: 1 })
    const final = await list.evaluateAll(paneState)
    expect(final.lastFullyInside, 'last row clipped by the pane').toBe(true)
    expect(final.documentTop).toBe(initial.documentTop)
  } finally {
    if (cdp) await cdp.detach()
  }
}

for (const touch of [false, true]) {
  test.describe(touch ? 'Mobile touch' : 'Desktop wheel', () => {
    test.use({ viewport: touch ? { width: 390, height: 844 } : { width: 1100, height: 720 }, isMobile: touch, hasTouch: touch })
    for (const surface of ['My chats', 'expanded automated group', 'global results']) {
      test(`scrolls the ${surface} pane from over its rows until the last row is fully visible`, async ({ page }) => {
        const mine = summaries(RECENT[0], 32), automated = summaries(TRIG, 32)
        await mockSearch(page, { answer: { hits: mine.map(chat => hit(chat, 4, 'user', 'A matching passage in the transcript.', [])) } })
        await mockBrowse(page, mine, automated)
        await page.goto(touch ? '/app/chats/all/' : '/app/chats/all')
        let list = browseRows(page)
        if (surface === 'expanded automated group') {
          await page.getByTestId('all-chats-tab-automated').click()
          await page.getByRole('button', { name: /show all 32/i }).click()
          list = history(page).getByTestId('automated-chat')
        } else if (surface === 'global results') {
          list = rows(page)
          await search(page).fill('matching')
          await expect(panel(page).getByTestId('chats-snippet')).toHaveCount(32)
          await search(page).press('Tab') // leave the field before swiping
        }
        await expect(list).toHaveCount(32)
        await reachLast(page, list, touch)
      })
    }
  })
}

test('global search works from a remembered empty automated tab; clear restores that tab', async ({ page }) => {
  const { requests } = await mockSearch(page, { answer: TWO_HITS })
  await mockBrowse(page, RECENT, [])
  await page.addInitScript(() => localStorage.setItem('localai_all_chats_tab', 'automated'))
  await page.goto('/app/chats/all')
  await expect(page.getByTestId('automated-empty')).toBeVisible()
  const field = search(page)
  await expect(field).not.toBeFocused()
  await page.keyboard.press('ControlOrMeta+k')
  await expect(field).toBeFocused()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await field.fill('qdrant')
  await expect(rows(page)).toHaveCount(2)
  expect(requests.at(-1)).toEqual({ q: 'qdrant', limit: '50' })
  await expect(rows(page).nth(1)).toContainText('Backup notes')
  await expect(panel(page).getByRole('button', { name: /^(clear all|clear shown)$/i })).toHaveCount(0)
  await panel(page).getByRole('button', { name: /clear.*search/i }).click()
  await expect(field).toHaveValue('')
  await expect(field).toBeFocused()
  await expect(page.getByTestId('automated-empty')).toBeVisible()
})

test('deep browse shortcut restores the hit on Back and Forward/Back, then clear restores the browse row', async ({ page }) => {
  const mine = summaries(RECENT[0], 40)
  const hits = [...mine.slice(0, 24).map(chat => hit(chat, 1, 'user', 'Qdrant setup', [])), TWO_HITS.hits[0]]
  await mockSearch(page, { answer: { hits }, delay: 100 })
  await mockBrowse(page, mine, [])
  await page.goto('/app/chats/all')
  const browse = browseRows(page)
  await expect(browse).toHaveCount(40)
  await reachLast(page, browse, false)
  const { firstVisibleId: anchorId } = await browse.evaluateAll(paneState)
  expect(anchorId).toBeTruthy()
  const field = search(page)
  await page.keyboard.press('ControlOrMeta+k')
  await expect(field).toBeFocused()
  await field.fill('qdrant')
  const range = panel(page).getByTestId('chats-filter-range')
  await range.selectOption('week')
  await expect(rows(page)).toHaveCount(hits.length)
  const target = rows(page).filter({ hasText: RECENT[0].title })
  await reachLast(page, rows(page), false)
  await target.click()
  const transcript = /\/app\/chats\/c1\?seq=42$/
  await expect(page).toHaveURL(transcript)
  await expect(page.locator('[data-testid="chat-message"][data-index="42"]')).toBeInViewport()
  for (let visit = 0; visit < 2; visit++) {
    if (visit) {
      await page.goForward()
      await expect(page).toHaveURL(transcript)
    }
    await page.goBack()
    await expect(page).toHaveURL(/\/app\/chats\/all$/)
    await expect(field).toHaveValue('qdrant')
    await expect(range).toHaveValue('week')
    await expect(target).toBeInViewport({ ratio: 1 })
  }
  await panel(page).getByRole('button', { name: /clear search/i }).click()
  await expect(field).toHaveValue('')
  await expect(field).toBeFocused()
  await expect(page.getByTestId('all-chats-list').locator(`[data-browse-chat="${anchorId}"]`)).toBeInViewport()
})

test('keyboard opens a My chats browse row without a search', async ({ page }) => {
  const { requests } = await mockSearch(page, { answer: { hits: [] } })
  await page.goto('/app/chats/all')
  await expect(browseRows(page)).toHaveCount(2)
  await page.keyboard.press('ControlOrMeta+k')
  await expect(search(page)).toBeFocused()
  const list = page.getByTestId('all-chats-list').getByRole('listbox')
  // Tab from the empty field through the page controls to the browse list.
  // Do not focus the list programmatically: it must be a real tab stop.
  for (let i = 0; i < 12 && !await list.evaluate(el => el === document.activeElement); i++) {
    await page.keyboard.press('Tab')
  }
  await expect(list).toBeFocused()
  await page.keyboard.press('ArrowDown')
  await expect(browseRows(page).nth(1)).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/app\/chats\/c2$/)
  expect(requests).toEqual([])
})
