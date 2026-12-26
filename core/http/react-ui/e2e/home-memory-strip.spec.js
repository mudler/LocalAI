import { test, expect } from './coverage-fixtures.js'
import { mockHome, mockUser, noWellKnown, showMachine } from './home-fixtures.js'

// The rows of the Home memory strip: a model opens its logs and has a menu of
// actions, and in a cluster a node opens its page.

const GB = 1024 * 1024 * 1024

// A slash and a space, so an address that is not encoded does not pass.
const ID = 'org/model one'
const ENCODED = 'org%2Fmodel%20one'
const LOADED = [{ id: ID, backend: 'llama-cpp' }]

const NODES = [
  { id: 'node-a', name: 'gpu-a', status: 'healthy', total_vram: 24 * GB, available_vram: 17 * GB },
  { id: 'node-b', name: 'gpu-b', status: 'offline', total_vram: 0, available_vram: 0 },
]

async function openStrip(page, options) {
  await mockHome(page, { loaded: LOADED, ...options })
  await noWellKnown(page, 'ui')
  await showMachine(page)
  await page.goto('/app')
  const head = page.locator('.home-strip__head')
  await expect(head).toBeVisible({ timeout: 15_000 })
  await head.click()
  await expect(page.getByTestId('home-loaded-row')).toHaveCount(1)
}

const row = (page) => page.getByTestId('home-loaded-row')
const url = (path) => new RegExp(`${path}$`)

async function pick(page, item) {
  await row(page).getByRole('button', { name: `Actions for ${ID}` }).click()
  await page.getByRole('menuitem', { name: item }).click()
}

const MODES = {
  'single host': {},
  cluster: { features: { distributed: true }, nodes: NODES },
}

for (const [mode, options] of Object.entries(MODES)) {
  test.describe(`Home memory strip rows, ${mode}`, () => {
    test.beforeEach(async ({ page }) => { await openStrip(page, options) })

    test('a model row opens its logs', async ({ page }) => {
      // The corner of the row, away from the name: the whole row is the link.
      const link = row(page).getByRole('link', { name: `Open logs for ${ID}` })
      const box = await link.boundingBox()
      await link.click({ position: { x: box.width - 4, y: 4 } })
      await expect(page).toHaveURL(url(`/app/backend-logs/${ENCODED}`))
    })

    test('a model row works from the keyboard', async ({ page }) => {
      await row(page).getByRole('link').focus()
      await page.keyboard.press('Tab')
      await expect(row(page).getByRole('button', { name: `Actions for ${ID}` })).toBeFocused()
      await page.keyboard.press('Shift+Tab')
      await page.keyboard.press('Enter')
      await expect(page).toHaveURL(url(`/app/backend-logs/${ENCODED}`))
    })

    test('the menu edits the configuration', async ({ page }) => {
      await pick(page, 'Edit configuration')
      await expect(page).toHaveURL(url(`/app/model-editor/${ENCODED}`))
    })

    test('the menu opens the logs', async ({ page }) => {
      await pick(page, 'Logs')
      await expect(page).toHaveURL(url(`/app/backend-logs/${ENCODED}`))
    })

    test('the menu stops the model after a confirmation', async ({ page }) => {
      let body = null
      await page.route('**/backend/shutdown', route => {
        body = route.request().postDataJSON()
        return route.fulfill({ json: {} })
      })
      await pick(page, 'Stop model')
      await expect(page).toHaveURL(url('/app'))
      await page.getByRole('button', { name: `Stop ${ID}` }).click()
      await expect.poll(() => body).toEqual({ model: ID })
    })
  })
}

test.describe('Home memory strip nodes', () => {
  test.beforeEach(async ({ page }) => { await openStrip(page, MODES.cluster) })

  test('a node row opens the node', async ({ page }) => {
    await page.getByRole('list', { name: 'Nodes' }).getByRole('link', { name: /gpu-a/ }).click()
    await expect(page).toHaveURL(url('/app/nodes/node-a'))
  })

  test('a node that is not healthy says so and still opens', async ({ page }) => {
    const down = page.getByRole('list', { name: 'Nodes' }).getByRole('link', { name: /gpu-b.*Not healthy/ })
    await down.click()
    await expect(page).toHaveURL(url('/app/nodes/node-b'))
  })

  test('All nodes opens the node list', async ({ page }) => {
    await page.getByRole('link', { name: 'All nodes' }).click()
    await expect(page).toHaveURL(url('/app/nodes'))
  })
})

test('a single host has no node rows and no node list link', async ({ page }) => {
  await openStrip(page)
  await expect(page.getByRole('link', { name: 'All nodes' })).toHaveCount(0)
  await expect(page.getByRole('list', { name: 'Nodes' })).toHaveCount(0)
})

// The targets are administrator pages. Others cannot read what is loaded, so
// they get no strip and with it no link or menu that would only send them back.
for (const [mode, options] of Object.entries(MODES)) {
  test(`someone who is not an administrator gets no rows to follow, ${mode}`, async ({ page }) => {
    await mockHome(page, { loaded: LOADED, ...options })
    await noWellKnown(page, 'home', 'ui')
    await mockUser(page)
    const models = page.waitForResponse('**/v1/models')
    await page.goto('/app')
    await models
    await expect(page.locator('.home-greeting')).toBeVisible({ timeout: 15_000 })
    await expect(page.locator('.home-strip__head')).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'All nodes' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: `Actions for ${ID}` })).toHaveCount(0)
  })
}
