import { test, expect } from './coverage-fixtures.js'
import { noWellKnown } from './home-fixtures.js'
import { adminItem } from './admin-nav.js'
import { stubAddonRoutes } from './addons-fixtures.js'

test.describe('Navigation', () => {
  test('/ redirects to /app', async ({ page }) => {
    await page.goto('/')
    await expect(page).toHaveURL(/\/app/)
  })

  test('/app shows the home page', async ({ page }) => {
    await page.goto('/app')
    await expect(page.locator('.sidebar')).toBeVisible()
    await expect(page.locator('.home-page')).toBeVisible()
  })

  test('top menu exposes Home and Models', async ({ page }) => {
    await page.goto('/app')
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app"]')).toBeVisible()
    const models = page.locator('.sidebar-nav a.nav-item[href="/app/models"]')
    await expect(models).toBeVisible()
    await expect(models.locator('.nav-label')).toHaveText('Models')
  })

  test('the sidebar has Files, Agents, Connections, Knowledge, Skills, Models and Add-ons, then the recent chats; no Chats entry, no Settings and no Create tier', async ({ page }) => {
    // Other specs write the shared user's nav.json, which reorders the sidebar.
    await noWellKnown(page, 'nav')
    await stubAddonRoutes(page)
    await page.goto('/app')
    await expect(page.locator('.sidebar-section-title', { hasText: 'Create' })).toHaveCount(0)
    // Home is where a chat starts: Chats is not an entry of its own.
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app/chats"]')).toHaveCount(0)
    await expect(page.getByTestId('sidebar-chats')).toBeVisible()
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app/chats/all"]')).toBeVisible()
    for (const href of ['/app/files', '/app/agents', '/app/chats/connectors', '/app/collections', '/app/skills', '/app/models', '/app/addons']) {
      await expect(page.locator(`.sidebar-nav a.nav-item[href="${href}"]`).first()).toBeVisible()
    }
    // One item for accounts, messaging and MCP servers, in Build after Skills.
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app/mcp-connectors"]')).toHaveCount(0)
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app/chats/connectors"] .nav-label')).toHaveText('Connections')
    const hrefs = await page.locator('.sidebar-nav a.nav-item').evaluateAll(els => els.map(e => e.getAttribute('href')))
    expect(hrefs.indexOf('/app/chats/connectors')).toBe(hrefs.indexOf('/app/skills') + 1)
    // Settings lives under the Operate hub, not in the sidebar.
    await expect(page.locator('.sidebar-nav a.nav-item[href="/app/settings"]')).toHaveCount(0)
    await page.locator('.sidebar-nav a.nav-item', { hasText: 'Administration' }).click()
    await expect(page).toHaveURL(/\/app\/operate$/)
    const settingsItem = adminItem(page, '/app/settings')
    await expect(settingsItem).toBeVisible()
    await settingsItem.click()
    await expect(page).toHaveURL(/\/app\/settings/)
    await expect(adminItem(page, '/app/settings')).toHaveAttribute('aria-current', 'page')
    // Studio and Talk are add-ons: the sidebar does not list them; they are in the drawer while installed.
    for (const href of ['/app/addons/studio/studio', '/app/addons/talk/talk']) {
      await expect(page.locator(`.sidebar-nav a.nav-item[href="${href}"]`)).toHaveCount(0)
    }
  })

  test('Administration is pinned at the bottom, outside any section, and there is no Build entry', async ({ page }) => {
    await page.goto('/app')
    // It is not an item of any group.
    const admin = page.locator('.sidebar-nav--pinned a.nav-item', { hasText: 'Administration' })
    await expect(admin).toBeVisible()
    await expect(page.locator('.sidebar-section a.nav-item', { hasText: 'Administration' })).toHaveCount(0)
    // It sits below the scrolling nav and above the footer controls.
    const [adminBox, homeBox, footerBox] = await Promise.all([
      admin.boundingBox(),
      page.locator('.sidebar-nav a.nav-item', { hasText: 'Home' }).boundingBox(),
      page.locator('.sidebar-footer').boundingBox(),
    ])
    expect(adminBox.y).toBeGreaterThan(homeBox.y)
    expect(adminBox.y + adminBox.height).toBeLessThanOrEqual(footerBox.y)
    await expect(page.locator('.sidebar-nav a.nav-item', { hasText: 'Build' })).toHaveCount(0)
  })

  test('the old Build address opens the models, and Import starts from adding a model', async ({ page }) => {
    await page.goto('/app/build')
    await expect(page).toHaveURL(/\/app\/models/)
    await page.goto('/app/model-editor')
    await page.getByTestId('add-model-import').click()
    await expect(page).toHaveURL(/\/app\/import-model$/)
  })

  const item = (page, href) => page.locator(`.sidebar-nav a.nav-item[href="${href}"]`)

  test('Agents is active on its page and on Triggers', async ({ page }) => {
    await page.goto('/app')
    await item(page, '/app/agents').click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    await expect(item(page, '/app/agents')).toHaveClass(/active/)
    // Triggers belong to the agents.
    await page.goto('/app/triggers')
    await expect(item(page, '/app/agents')).toHaveClass(/active/)
    await expect(item(page, '/app/chats/all')).not.toHaveClass(/active/)
  })

  for (const path of ['/app/chats/connectors', '/app/chats/connectors?tab=messaging', '/app/mcp-connectors']) {
    test(`Connections is active, not Agents or Chats, on ${path}`, async ({ page }) => {
      await page.goto(path)
      await expect(item(page, '/app/chats/connectors')).toHaveClass(/active/)
      await expect(item(page, '/app/agents')).not.toHaveClass(/active/)
      await expect(item(page, '/app/chats/all')).not.toHaveClass(/active/)
    })
  }

  test('the sidebar opens Connections from Agents, then Knowledge', async ({ page }) => {
    await page.goto('/app/mcp-connectors')
    await item(page, '/app/agents').click()
    await item(page, '/app/chats/connectors').click()
    await expect(page.getByTestId('chat-connectors-page')).toBeVisible()
    await item(page, '/app/collections').click()
    await expect(page).toHaveURL(/\/app\/collections$/)
    await expect(item(page, '/app/collections')).toHaveClass(/active/)
    // Knowledge is a page of its own now, not a tab of a hub.
    await expect(page.locator('.dk-hubtabs')).toHaveCount(0)
  })

  test('the old MCP tab of the connectors opens the MCP connectors page', async ({ page }) => {
    await page.goto('/app/chats/connectors?kind=mcp')
    await expect(page).toHaveURL(/\/app\/mcp-connectors$/)
    await expect(page.getByTestId('mcp-connectors-page')).toBeVisible()
    await page.goto('/app/chats/connectors')
    await expect(page.getByRole('tab', { name: 'MCP server' })).toHaveCount(0)
    await expect(page.getByTestId('connections-tab-mcp')).toBeVisible()
  })

  test('Administration is a single entry that swaps in the Administration sidebar', async ({ page }) => {
    await page.goto('/app')
    const operate = page.locator('.sidebar-nav a.nav-item', { hasText: 'Administration' })
    await expect(operate).toBeVisible()
    await operate.click()
    await expect(page).toHaveURL(/\/app\/operate$/)
    await expect(adminItem(page, '/app/operate')).toHaveAttribute('aria-current', 'page')
  })

})
