import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { test, expect } from './coverage-fixtures.js'
import { ADMIN, MEMBER, app, mockAddons, ok, sessionFor } from './addons-fixtures.js'
import { holdHomeFiles, unlockHomeFiles } from './home-files-lock.js'

// Widgets of add-ons on Home. The add-on is the real module and style sheet of
// the slots fixture (tests/addons/fixture/ui/slots), which declares an example
// widget and one that throws; the apps list and the gateway are answered here.
// home.json is the real file on the test server.

test.describe.configure({ mode: 'serial', timeout: 60_000 })
holdHomeFiles(test)
test.afterAll(() => unlockHomeFiles())

const fixture = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../../tests/addons/fixture/ui/slots')
const manifest = JSON.parse(fs.readFileSync(path.join(fixture, 'manifest.json'), 'utf8'))
const BASE = `/api/addons/slots/assets/${'a'.repeat(64)}`
const SHOTS = process.env.WIDGET_SHOTS

const english = v => (typeof v === 'string' ? v : v.en)
const languages = v => (typeof v === 'string' ? undefined : v)
// The widgets as the apps list sends them.
const WIDGETS = manifest.capabilities.ui.widgets.map(w => ({
  ...w, title: english(w.title), titles: languages(w.title), description: english(w.description), descriptions: languages(w.description),
}))

const slots = (over = {}) => app({
  id: 'slots', name: 'slots', title: 'Slots fixture', icon: undefined, generation: 1, mainPage: '/app/addons/slots/home', tools: ['ping'], toolCount: 1,
  ui: { entry: `${BASE}/ui.js`, css: [`${BASE}/ui/style.css`], sdk: { min: 1, max: 2 }, pages: ['home'], widgets: WIDGETS },
  ...over,
})

const file = '/api/chats/files'
const upload = (request, widgets) => request.put(`${file}/content?path=${encodeURIComponent('/LocalAI/home.json')}&overwrite=1`, {
  data: JSON.stringify({ widgets }), headers: { 'Content-Type': 'application/octet-stream' },
})
const stored = async (request) => (await (await request.get(`${file}/content?path=${encodeURIComponent('/LocalAI/home.json')}`)).json()).widgets
const widget = (id, over = {}) => ({ id, type: 'addon', addon: 'slots', widget: 'example', ...over })
const chats = { id: 'recent', type: 'chats', title: 'Last chats' }

test.afterAll(async ({ request }) => { await request.delete(`${file}?path=${encodeURIComponent('/LocalAI/home.json')}`) })

// The fixture's style sheet restyles `body` and the host's classes on purpose.
// The screenshots take only the part that styles the example widget.
const OWN_STYLE = '/* The example Home widget'
const asset = (rel, ownStyle) => {
  const body = fs.readFileSync(path.join(fixture, rel), 'utf8')
  return ownStyle && rel.endsWith('.css') ? body.slice(body.indexOf(OWN_STYLE)) : body
}

async function setup(page, { apps = [slots()], user, permissions, assets = () => true, ownStyle = false } = {}) {
  if (user) await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, permissions) }))
  const state = await mockAddons(page, { apps, dispatch: (body) => (body.action === 'read' ? ok({ pong: true }) : null) })
  state.assets = []
  await page.route(/\/api\/addons\/slots\/assets\//, route => {
    const rel = new URL(route.request().url()).pathname.split('/').slice(6).join('/')
    state.assets.push(rel)
    if (!assets(state.assets.length)) return route.fulfill({ status: 403, json: { error: { type: 'addon_error', message: 'Addon request denied' } } })
    return route.fulfill({ contentType: rel.endsWith('.css') ? 'text/css' : 'text/javascript', body: asset(rel, ownStyle) })
  })
  return state
}

const tile = (page, id) => page.getByTestId(`home-widget-${id}`)

test('installing an add-on mounts nothing; the person adds its widget in Edit layout with an offered size', async ({ page, request }) => {
  await upload(request, [chats])
  const state = await setup(page)
  await page.goto('/app')
  await expect(tile(page, 'recent')).toBeVisible()
  await expect(page.getByTestId('fx-widget')).toHaveCount(0)

  await page.getByTestId('home-edit-layout').click()
  const offers = page.getByTestId('home-layout-addons')
  await expect(offers.getByRole('heading', { name: 'From add-ons' })).toBeVisible()
  await expect(offers.getByTestId('home-layout-addon-widget')).toHaveCount(2)
  await expect(offers).toContainText('Reads from its add-on, notifies and opens its page.')
  // The list comes from the apps list alone: no module was loaded.
  expect(state.assets).toEqual([])

  await offers.getByRole('button', { name: 'Add Broken widget' }).click()
  const broken = page.getByTestId('home-layout-row').last()
  await expect(broken.getByTestId('home-layout-size').getByRole('button')).toHaveText(['S', 'M'])
  await broken.getByRole('button', { name: 'Remove' }).click()

  await offers.getByRole('button', { name: 'Add Example widget' }).click()
  const row = page.getByTestId('home-layout-row').last()
  await expect(row.getByTestId('home-layout-size').getByRole('button')).toHaveText(['S', 'M', 'L'])
  await expect(row.getByTestId('home-layout-size-m')).toHaveAttribute('aria-pressed', 'true')
  await expect(row.getByTestId('home-layout-type')).toHaveCount(0)
  await expect(page.getByTestId('home-layout-block').last()).toContainText('Example widget')
  await row.getByTestId('home-layout-size-l').click()
  await page.getByTestId('home-layout-save').click()

  await expect.poll(() => stored(request)).toEqual([chats, { id: 'example', type: 'addon', addon: 'slots', widget: 'example', size: 'l' }])
  const added = tile(page, 'example')
  await expect(added).toHaveAttribute('data-state', 'ready')
  await expect(added.getByRole('heading')).toContainText('Example widget')
  await expect(added.getByRole('heading')).toContainText('Slots fixture')
  await expect(added.getByTestId('fx-widget')).toHaveAttribute('data-size', 'l')
  // The add-on's style sheet reaches its own root and nothing of the host's:
  // not the frame, not its title, not the editor.
  const painted = locator => locator.evaluate(el => getComputedStyle(el).backgroundColor)
  const RED = 'rgb(255, 0, 0)'
  await expect.poll(() => painted(added.locator('[data-addon="slots"]'))).toBe(RED)
  expect(await painted(added)).not.toBe(RED)
  await expect(added.getByRole('heading')).not.toHaveCSS('color', RED)
  await page.getByTestId('home-edit-layout').click()
  expect(await painted(page.getByTestId('home-layout-addon-widget').first())).not.toBe(RED)
  await page.getByTestId('home-layout-editor').getByRole('button', { name: 'Cancel' }).click()
  await expect(added.getByTestId('fx-widget-answer')).toHaveText('The add-on answered.')
  await expect.poll(() => state.log.dispatch.filter(b => b.addonId === 'slots').at(-1)).toMatchObject({ addonId: 'slots', generation: 1, action: 'read', arguments: { tool: 'ping' } })
  // Size l is the widest tile, as high as its content and no higher than three rows.
  const grid = page.getByTestId('home-widget-grid')
  const cols = await grid.getAttribute('data-cols')
  await expect(added).toHaveAttribute('data-cw', cols)
  await expect.poll(async () => Number(await added.getAttribute('data-rh'))).toBeGreaterThan(1)
  expect(Number(await added.getAttribute('data-rh'))).toBeLessThanOrEqual(3)
})

test('the title and the size of the file are used, and a size the widget does not offer is the default', async ({ page, request }) => {
  await upload(request, [widget('small', { size: 's', title: 'My corner' }), widget('plain'), widget('odd', { widget: 'broken', size: 'l' })])
  await setup(page)
  await page.goto('/app')
  await expect(tile(page, 'small').getByRole('heading')).toContainText('My corner')
  await expect(tile(page, 'small').getByTestId('fx-widget')).toHaveAttribute('data-size', 's')
  await expect(tile(page, 'small')).toHaveAttribute('data-cw', '1')
  await expect(tile(page, 'plain').getByTestId('fx-widget')).toHaveAttribute('data-size', 'm')
  await expect(tile(page, 'odd')).toHaveAttribute('data-size', 's')
})

test('a widget opens its add-on page and notifies from Home', async ({ page, request }) => {
  await upload(request, [widget('go')])
  await setup(page)
  await page.goto('/app')
  await tile(page, 'go').getByRole('button', { name: 'Say hello' }).click()
  await expect(page.getByText('Hello from the example widget')).toBeVisible()
  await tile(page, 'go').getByRole('button', { name: 'Open the add-on' }).click()
  await expect(page).toHaveURL(/\/app\/addons\/slots\/home$/)
  await expect(page.getByTestId('addon-surface')).toContainText('Slots home')
  await page.goBack()
  await expect(tile(page, 'go').getByTestId('fx-widget-answer')).toHaveText('The add-on answered.')
})

test('a widget that throws says so in its own tile and leaves Home working', async ({ page, request }) => {
  await upload(request, [widget('bad', { widget: 'broken' }), widget('good'), chats])
  await setup(page)
  await page.goto('/app')
  const bad = tile(page, 'bad')
  await expect(bad.getByTestId('addon-widget-error')).toContainText('This widget did not load')
  await bad.getByRole('button', { name: 'Try again' }).click()
  await expect(bad.getByTestId('addon-widget-error')).toBeVisible()
  await expect(tile(page, 'good').getByTestId('fx-widget')).toBeVisible()
  await expect(tile(page, 'recent')).toBeVisible()
  await expect(page.getByTestId('home-edit-layout')).toBeVisible()
})

test('a module that does not load can be tried again', async ({ page, request }) => {
  await upload(request, [widget('retry')])
  let serve = false
  await setup(page, { assets: () => serve })
  await page.goto('/app')
  await expect(tile(page, 'retry').getByTestId('addon-widget-error')).toBeVisible()
  serve = true
  await tile(page, 'retry').getByRole('button', { name: 'Try again' }).click()
  await expect(tile(page, 'retry').getByTestId('fx-widget')).toBeVisible()
})

test('a removed add-on, an unknown widget and an add-on turned off say so and can be removed', async ({ page, request }) => {
  const keep = { id: 'recent', type: 'chats', title: 'Last chats', note: 'kept' }
  await upload(request, [widget('gone', { addon: 'nothing-here' }), widget('old', { widget: 'was-removed' }), widget('off', { addon: 'resting' }), keep])
  const state = await setup(page, { user: ADMIN, apps: [slots(), slots({ id: 'resting', title: 'Resting', enabled: false, state: 'stopped', ui: undefined })] })
  await page.goto('/app')
  await expect(tile(page, 'gone').getByTestId('addon-widget-removed')).toContainText('Nothing-here is not installed, or you cannot use it.')
  await expect(tile(page, 'old').getByTestId('addon-widget-gone')).toContainText('Slots fixture no longer offers this widget.')
  await expect(tile(page, 'off').getByTestId('addon-widget-off')).toContainText('Resting is turned off.')
  // Nothing was loaded for any of them.
  expect(state.assets).toEqual([])
  await tile(page, 'gone').getByRole('button', { name: 'Remove widget' }).click()
  await expect(tile(page, 'gone')).toHaveCount(0)
  await expect.poll(() => stored(request)).toEqual([widget('old', { widget: 'was-removed' }), widget('off', { addon: 'resting' }), keep])
})

test('an add-on that goes away while Home is open is withdrawn, and comes back with it', async ({ page, request }) => {
  await upload(request, [widget('live')])
  const state = await setup(page)
  await page.goto('/app')
  await expect(tile(page, 'live').getByTestId('fx-widget')).toBeVisible()
  const listed = state.apps
  state.apps = []
  await expect(tile(page, 'live').getByTestId('addon-widget-removed')).toBeVisible({ timeout: 20_000 })
  await expect(page.getByTestId('fx-widget')).toHaveCount(0)
  await expect(page.locator('style[data-addon-style="slots"]')).toHaveCount(0)
  state.apps = listed
  await expect(tile(page, 'live').getByTestId('fx-widget')).toBeVisible({ timeout: 20_000 })
})

test('a person without add-ons gets no add-on widget and is offered none', async ({ page, request }) => {
  await upload(request, [widget('denied'), chats])
  const state = await setup(page, { user: MEMBER, permissions: { addons: false, chats: true } })
  await page.goto('/app')
  await expect(tile(page, 'denied').getByTestId('addon-widget-denied')).toContainText('You cannot use add-ons.')
  await page.getByTestId('home-edit-layout').click()
  await expect(page.getByTestId('home-layout-addons')).toHaveCount(0)
  expect(state.assets).toEqual([])
})

// Screenshots for review, only when a folder is named.
test('screenshots of Home with the example widget', async ({ page, request }) => {
  test.skip(!SHOTS, 'set WIDGET_SHOTS to a folder')
  await upload(request, [widget('big', { size: 'l' }), widget('mid'), widget('mine', { size: 's', title: 'Small one' }), widget('bad', { widget: 'broken' }), widget('gone', { addon: 'nothing-here' }), chats])
  await setup(page, { ownStyle: true })
  for (const theme of ['light', 'dark']) {
    for (const [name, width, height] of [['wide', 1280, 900], ['phone', 390, 844]]) {
      await page.setViewportSize({ width, height })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await page.goto('/app')
      await expect(tile(page, 'big').getByTestId('fx-widget-answer')).toHaveText('The add-on answered.')
      await page.evaluate(next => { document.documentElement.setAttribute('data-theme', next) }, theme)
      await page.waitForTimeout(500)
      await page.getByTestId('home-widgets').scrollIntoViewIfNeeded()
      await page.getByTestId('home-widgets').screenshot({ path: `${SHOTS}/widgets-${name}-${theme}.png` })
      await page.screenshot({ path: `${SHOTS}/home-${name}-${theme}.png`, fullPage: true })
      await page.getByTestId('home-edit-layout').click()
      await page.getByTestId('home-layout-editor').screenshot({ path: `${SHOTS}/editor-${name}-${theme}.png` })
    }
  }
})
