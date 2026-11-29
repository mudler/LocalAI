import { test, expect } from './coverage-fixtures.js'
import { hit, minutesAgo, mockSearch, RECENT, TRIG, TWO_HITS } from './chats-search.js'

const history = page => page.getByTestId('all-chats-page')
const search = page => history(page).getByRole('combobox', { name: /search all chats/i })
const rows = page => history(page).getByTestId('chats-row')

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

// Hit-test a visible row for each gesture. Locator.hover(), click(), or focus()
// on a later row would scroll it into view even inside an overflow:hidden shell.
async function reachLast(page, list, touch) {
  const last = list.last()
  await expect(last).not.toBeInViewport()
  const cdp = touch && await page.context().newCDPSession(page)
  try {
    await expect(async () => {
      const point = await list.evaluateAll(nodes => {
        for (const node of nodes) {
          const r = node.getBoundingClientRect()
          const x = Math.round(r.x + r.width / 2), y = Math.round(r.y + r.height / 2)
          if (y > innerHeight / 3 && y < innerHeight - 8 && node.contains(document.elementFromPoint(x, y))) return { x, y }
        }
      })
      expect(point, 'gesture must start over a history row').toBeTruthy()
      const { x, y } = point
      if (touch) {
        const send = (type, touchPoints) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints })
        await send('touchStart', [{ x, y }])
        for (let i = 1; i <= 5; i++) await send('touchMove', [{ x, y: y - 40 * i }])
        await send('touchEnd', [])
      } else {
        await page.mouse.move(x, y)
        await page.mouse.wheel(0, 680)
      }
      await expect(last).toBeInViewport({ timeout: 250 })
    }).toPass({ timeout: 10000, intervals: [50] })
  } finally {
    if (cdp) await cdp.detach()
  }
}

for (const touch of [false, true]) {
  test.describe(touch ? 'Mobile touch' : 'Desktop wheel', () => {
    test.use({ viewport: touch ? { width: 390, height: 844 } : { width: 1100, height: 720 }, isMobile: touch, hasTouch: touch })
    for (const surface of ['My chats', 'expanded automated group', 'global results']) {
      test(`reaches the last row of ${surface} from over the rows`, async ({ page }) => {
        const mine = summaries(RECENT[0], 32), automated = summaries(TRIG, 32)
        await mockSearch(page, { answer: { hits: mine.map(chat => hit(chat, 4, 'user', 'A matching passage in the transcript.', [])) } })
        await mockBrowse(page, mine, automated)
        await page.goto(touch ? '/app/chats/all/' : '/app/chats/all')
        let list = rows(page)
        if (surface === 'expanded automated group') {
          await page.getByTestId('all-chats-tab-automated').click()
          await page.getByRole('button', { name: /show all 32/i }).click()
          list = history(page).getByTestId('automated-chat')
        } else if (surface === 'global results') {
          await search(page).fill('matching')
          await expect(history(page).getByTestId('chats-snippet')).toHaveCount(32)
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
  await expect(history(page).getByRole('button', { name: /^(clear all|clear shown)$/i })).toHaveCount(0)
  await history(page).getByRole('button', { name: /clear.*search/i }).click()
  await expect(field).toHaveValue('')
  await expect(field).toBeFocused()
  await expect(page.getByTestId('automated-empty')).toBeVisible()
})
