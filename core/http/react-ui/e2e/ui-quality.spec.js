import { test, expect } from './coverage-fixtures.js'
import { mockHome } from './home-fixtures.js'
import { offerMockModel, watchProblems, composer, openNewChat } from './journey-fixtures.js'

// Cross-cutting quality of the pages on the real test server: a quiet console,
// no sideways scroll on a phone, the redirects of the removed pages, the theme,
// the language and the keyboard. Selectors are roles and visible text.

// Pages of the shell. The test server runs no add-on host and is not
// distributed, so these two answers are expected and do not count.
const EXPECTED = [
  /Failed to load resource/, // the browser line has no address; the response check below names it
  /\/api\/addons\//, /\/api\/nodes/, /\/api\/collections/, /\/api\/(fine-tuning|quantization)\//,
  /notifications\/events/, /\/backends\/known/,
  // The sidebar notes the first day it labels Pages as new in the seen record
  // of user.json, from the version it read. Every spec of the run shares the
  // test server's one user, so another tab can write first: the save answers
  // 409 and useSeen reads the file again and retries. A conflict it resolves
  // is not a problem of the page.
  /^409 \/api\/chats\/wellknown\/user$/,
]

const ROUTES = [
  '/app', '/app/chats/all', '/app/chats/skills', '/app/chats/agents', '/app/chats/triggers', '/app/chats/connectors',
  '/app/chats/conversion', '/app/files', '/app/collections', '/app/build', '/app/operate', '/app/models',
  '/app/settings', '/app/usage', '/app/account', '/app/changes?tab=history', '/app/traces', '/app/backends', '/app/changes',
]

const PHONE = { width: 390, height: 844 }

test.describe('Every page of the shell', () => {
  for (const route of ROUTES) {
    test(`${route} loads quietly and fits a phone`, async ({ page }) => {
      await page.setViewportSize(PHONE)
      await offerMockModel(page)
      const watch = watchProblems(page, { ignore: EXPECTED })
      await page.goto(route)
      await expect(page.getByRole('heading', { level: 1 }).or(page.getByRole('heading', { level: 2 })).first()).toBeVisible({ timeout: 20_000 })
      // Let the lazy chunks and first reads settle before judging.
      await page.evaluate(() => new Promise(r => setTimeout(r, 750)))
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
      expect(overflow).toBeLessThanOrEqual(1)
      expect(watch.problems()).toEqual([])
      // No translation key shows as text.
      const body = await page.locator('body').innerText()
      expect(body).not.toMatch(/\b(?:errors|composer|list|attach|pending|skillsPage|agentsPage|triggersPage|connectorsPage|mcpPage|confirmDelete)\.[a-zA-Z]+\b/)
    })
  }
})

test.describe('Removed pages', () => {
  const MAP = [
    ['/app/chat', /\/app$/],
    ['/app/chat/some-model', /\/app\?model=some-model$/],
    ['/app/chats', /\/app$/],
    ['/app/chats?model=some-model', /\/app\?model=some-model$/],
    ['/app/chats/agents', /\/app\/agents$/],
    ['/app/chats/skills', /\/app\/skills$/],
    // The triggers became automations: the old addresses open the list.
    ['/app/chats/triggers', /\/app\/automations$/],
    ['/app/agent-jobs', /\/app\/automations$/],
    ['/app/triggers', /\/app\/automations$/],
  ]
  for (const [from, to] of MAP) {
    test(`${from} opens its current page`, async ({ page }) => {
      await page.goto(from)
      await expect(page).toHaveURL(to)
    })
  }
  test('an address that never existed shows the not-found page, not a blank one', async ({ page }) => {
    await page.goto('/app/no-such-page')
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  })
})

test.describe('Theme and language', () => {
  test('the theme choice sticks across a reload', async ({ page }) => {
    await page.goto('/app')
    const html = page.locator('html')
    const read = () => page.evaluate(() => document.documentElement.getAttribute('data-theme') || document.documentElement.className)
    const before = await read()
    await page.getByRole('button', { name: /Switch to (dark|light) mode/ }).click()
    // The switch runs inside a view transition and the choice is stored in an
    // effect, so wait for both to land before reading it and reloading.
    await expect(html).not.toHaveAttribute('data-theme', before)
    const after = await read()
    await page.waitForFunction(v => localStorage.getItem('localai.theme') === v, after)
    await page.reload()
    const again = await page.evaluate(() => document.documentElement.getAttribute('data-theme') || document.documentElement.className)
    expect(again).toBe(after)
  })

  test('switching the language to Italian changes the sidebar and leaves no raw key behind', async ({ page }) => {
    // Five full page loads: too many for the default budget on a loaded CI
    // runner with coverage.
    test.slow()
    await page.goto('/app')
    await page.getByRole('button', { name: 'Change language' }).click()
    await page.getByRole('option', { name: /Italiano/ }).click()
    await expect(page.getByRole('link', { name: 'File', exact: true })).toBeVisible()
    for (const route of ['/app/chats/all', '/app/agents', '/app/files', '/app/skills']) {
      await page.goto(route)
      await expect(page.getByRole('heading').first()).toBeVisible({ timeout: 15_000 })
      const body = await page.locator('body').innerText()
      expect(body, route).not.toMatch(/\b(?:errors|composer|list|attach|agentsPage|skillsPage|triggersPage)\.[a-zA-Z]+\b/)
    }
  })

  test('a language the chats pages are not translated into shows English, not keys', async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('i18nextLng', 'de'))
    await offerMockModel(page)
    await openNewChat(page)
    await expect(composer(page)).toBeVisible()
    await expect(page.getByTestId('chat-send')).toBeVisible()
  })
})

test.describe('Keyboard', () => {
  test('Tab reaches the sidebar links and Enter follows one', async ({ page }) => {
    await page.goto('/app')
    const nav = page.getByRole('complementary', { name: 'Primary navigation' })
    await nav.getByRole('link', { name: 'All chats' }).focus()
    await expect(nav.getByRole('link', { name: 'All chats' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(page).toHaveURL(/\/app\/chats\/all$/)
  })

  test('on the chats page the composer takes keyboard input, Enter sends and Shift+Enter adds a line', async ({ page }) => {
    await offerMockModel(page)
    await openNewChat(page)
    await composer(page).focus()
    await page.keyboard.type('line one')
    await page.keyboard.press('Shift+Enter')
    await page.keyboard.type('line two')
    await expect(composer(page)).toHaveValue('line one\nline two')
    await page.keyboard.press('Enter')
    await expect(page).toHaveURL(/\/app\/chats\/[0-9a-f]+$/)
  })

  test('the Home slash menu opens with / and closes with Escape', async ({ page }) => {
    await mockHome(page)
    await page.goto('/app')
    const box = page.getByRole('combobox', { name: 'Message' }) // the Home command bar
    await box.focus()
    await page.keyboard.type('/')
    await expect(page.getByRole('listbox', { name: 'Actions' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('listbox', { name: 'Actions' })).toBeHidden()
  })

  test('Home stays on screen and keeps the typing while its widgets load their strings', async ({ page }) => {
    // A widget reads the pages strings, which load only when one first shows.
    // Their load is held until the menu is open, so the composer is in use
    // while it ends.
    await mockHome(page)
    const doc = (name, data) => ({ name, path: `/${name}.json`, exists: true, version: 1, data, valid: true, errors: [] })
    await page.route('**/api/chats/wellknown/home', route => route.fulfill({ json: doc('home', { widgets: [{ id: 'notes', type: 'list', title: 'Notes', source: 'data/w-notes.json' }] }) }))
    await page.route('**/api/chats/wellknown/widget-data*', route => route.fulfill({ json: doc('widget-data', { items: [{ label: 'Buy stamps' }] }) }))
    let release
    const held = new Promise(resolve => { release = resolve })
    let asked = false
    await page.route('**/locales/en/pages.json', async route => { asked = true; await held; await route.continue() })

    await page.goto('/app')
    await expect.poll(() => asked).toBe(true)
    const box = page.getByRole('combobox', { name: 'Message' })
    await box.focus()
    await page.keyboard.type('/')
    await expect(page.getByRole('listbox', { name: 'Actions' })).toBeVisible()
    release()
    await expect(page.getByText('Buy stamps')).toBeVisible()
    await expect(box).toBeFocused()
    await expect(box).toHaveValue('/')
  })

  test('the delete dialog holds the focus and Escape cancels it', async ({ page }) => {
    await page.goto('/app/skills')
    const r = await page.request.post('/api/chats/skills', { data: { layer: 'personal', name: `kb-${Date.now().toString(36)}`, description: 'x', body: 'y' } })
    test.skip(!r.ok(), 'files are off on this server build')
    await page.reload()
    await page.getByRole('button', { name: 'Delete', exact: true }).first().click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(dialog.locator(':focus')).toHaveCount(1)
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
  })
})
