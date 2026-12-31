import { test, expect } from './coverage-fixtures.js'
import { mockLedger, openFilters, closeFilters, openContext } from './ledger-fixtures.js'

// The condensed Models page: one header row (title, view switcher, host chip,
// Add model menu) and one toolbar row (library, search, context, Filters,
// density). Everything that used to stand above the table is still one or two
// presses away; these specs check where each control went.

const rows = (page) => page.locator('[data-testid="discover-rail-item"]')
const pane = (page) => page.getByTestId('discover-pane')

async function open(page, options = {}, url = '/app/models') {
  const state = await mockLedger(page, options)
  await page.goto(url)
  await expect(rows(page).first()).toBeVisible({ timeout: 15_000 })
  return state
}

test.describe('Models toolbar - header', () => {
  test('the header is one row: title, view switcher, host chip and Add model', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    await open(page)
    const title = await page.getByRole('heading', { level: 1, name: 'Models' }).boundingBox()
    const tabs = await page.getByTestId('models-tabs').boundingBox()
    const chip = await page.getByTestId('disk-strip').boundingBox()
    const add = await page.getByTestId('models-add-menu').boundingBox()
    // One line: every part is centred within a few pixels of the title.
    const mid = (b) => b.y + b.height / 2
    for (const box of [tabs, chip, add]) expect(Math.abs(mid(box) - mid(title))).toBeLessThan(8)
    // The switcher follows the title; the chip and the menu sit at the right.
    expect(tabs.x).toBeGreaterThan(title.x + title.width - 1)
    expect(add.x).toBeGreaterThan(chip.x)
    // The supporting sentence is for screen readers only.
    await expect(page.getByText('Find a model that fits this machine')).toHaveClass(/dk-sr-only/)
  })

  test('Add model is one menu with four described items', async ({ page }) => {
    await open(page)
    await page.getByTestId('models-add-menu').click()
    const menu = page.getByRole('menu', { name: 'Ways to add a model' })
    await expect(menu).toBeVisible()
    const items = menu.getByRole('menuitem')
    await expect(items).toHaveCount(4)
    await expect(page.getByTestId('models-add-write')).toContainText('Write a configuration')
    await expect(page.getByTestId('models-add-write')).toContainText('Set the backend')
    await expect(page.getByTestId('models-add-import')).toContainText('Import a model')
    await expect(page.getByTestId('models-add-simulate')).toContainText('Test a gallery entry')
    await expect(page.getByTestId('models-connect-remote')).toContainText('Connect a remote')
  })

  test('the menu items go where the old buttons went', async ({ page }) => {
    await open(page)
    await page.getByTestId('models-add-menu').click()
    await page.getByTestId('models-add-import').click()
    await expect(page).toHaveURL(/\/app\/import-model/)
    await page.goBack()
    await page.getByTestId('models-add-menu').click()
    await page.getByTestId('models-add-write').click()
    await expect(page).toHaveURL(/\/app\/model-editor/)
    await page.goBack()
    await page.getByTestId('models-add-menu').click()
    await page.getByTestId('models-add-simulate').click()
    await expect(page).toHaveURL(/\/app\/gallery-simulator/)
  })

  test('the menu answers to the keyboard', async ({ page }) => {
    await open(page)
    await page.getByTestId('models-add-menu').focus()
    await page.keyboard.press('Enter')
    await expect(page.getByRole('menu')).toBeVisible()
    await page.keyboard.press('ArrowDown')
    await page.keyboard.press('Escape')
    await expect(page.getByRole('menu')).toHaveCount(0)
    await expect(page.getByTestId('models-add-menu')).toBeFocused()
  })

  test('the host chip opens Your host with the GPU, the memory, the disk and the cleanup', async ({ page }) => {
    await open(page)
    await page.getByTestId('disk-strip').click()
    const host = page.getByTestId('host-popover')
    await expect(host).toBeVisible()
    await expect(host.getByTestId('host-fact-gpu')).toContainText('24 GB of GPU memory')
    await expect(host.getByTestId('host-fact-memory')).toContainText('free of 64 GB')
    await expect(host.getByTestId('host-fact-disk')).toContainText('free of 931')
    await host.getByTestId('host-cleanup').click()
    await expect(page.getByRole('dialog', { name: /disk/i })).toBeVisible()
  })
})

test.describe('Models toolbar - filters', () => {
  test('the toolbar is one row', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    await open(page)
    const parts = ['models-library-menu', 'models-search', 'models-context-button', 'models-filters-button', 'density-toggle']
    const boxes = await Promise.all(parts.map(id => page.getByTestId(id).boundingBox()))
    const top = boxes[0].y
    for (const box of boxes) expect(Math.abs(box.y - top)).toBeLessThan(4)
  })

  test('Filters opens a popover with the switches, the use cases and the backend', async ({ page }) => {
    await open(page)
    const filters = page.getByTestId('models-filters-button')
    await expect(filters).toHaveAttribute('aria-expanded', 'false')
    const panel = await openFilters(page)
    await expect(filters).toHaveAttribute('aria-expanded', 'true')
    await expect(panel.getByTestId('models-collapse-variants')).toBeVisible()
    await expect(panel.getByText('Fits in GPU')).toBeVisible()
    await expect(panel.getByTestId('facet-chat')).toBeVisible()
    await expect(panel.locator('.models-filters__backend')).toBeVisible()
    // Nothing is on yet: no count, and Clear all has nothing to clear.
    await expect(page.getByTestId('models-filters-count')).toHaveCount(0)
    await expect(page.getByTestId('models-filters-clear')).toBeDisabled()
    await page.keyboard.press('Escape')
    await expect(panel).toBeHidden()
  })

  test('the button counts the filters on, and each one gets a removable chip', async ({ page }) => {
    await open(page)
    const panel = await openFilters(page)
    await panel.getByTestId('facet-chat').click()
    await panel.getByTestId('models-collapse-variants').getByRole('switch').click()
    await expect(page.getByTestId('models-filters-count')).toHaveText('2')
    await closeFilters(page)
    await expect(page.getByTestId('active-filter-facet-chat')).toHaveText('Chat')
    await expect(page.getByTestId('active-filter-builds')).toHaveText('Every build')
    await expect(page.getByTestId('active-filter-facet-chat')).toHaveAccessibleName('Remove filter: Chat')

    // The x of one chip removes that filter only.
    await page.getByTestId('active-filter-facet-chat').click()
    await expect(page.getByTestId('active-filter-facet-chat')).toHaveCount(0)
    await expect(page.getByTestId('models-filters-count')).toHaveText('1')

    // Clear removes the rest, and the line goes back to the row count.
    await page.getByTestId('models-active-clear').click()
    await expect(page.getByTestId('active-filter-builds')).toHaveCount(0)
    await expect(page.getByTestId('models-filters-count')).toHaveCount(0)
    await expect(page.getByTestId('models-count')).toBeVisible()
  })

  test('Clear all in the popover resets every filter', async ({ page }) => {
    await open(page)
    const panel = await openFilters(page)
    await panel.getByTestId('facet-tts').click()
    await panel.getByText('Fits in GPU').click()
    await expect(page.getByTestId('models-filters-count')).toHaveText('2')
    await page.getByTestId('models-filters-clear').click()
    await expect(page.getByTestId('models-filters-count')).toHaveCount(0)
    await expect(panel.getByTestId('facet-tts')).toHaveAttribute('aria-pressed', 'false')
  })

  test('the fit basis is one quiet line, with the full sentence in its title', async ({ page }) => {
    await open(page, { profile: 'nogpu' })
    const basis = page.getByTestId('fit-basis')
    await expect(basis).toHaveText('Fit for 32 GB of memory')
    await expect(basis).toHaveAttribute('title', /No GPU found\. Fit is measured against 32 GB of memory/)
  })

  test('Context opens the slider, which keeps its spoken value', async ({ page }) => {
    await open(page)
    await expect(page.getByTestId('models-context-button')).toHaveText(/Context 8K/)
    const slider = await openContext(page)
    await expect(slider).toHaveAttribute('aria-valuetext', '8K')
    await slider.fill('2')
    await expect(slider).toHaveAttribute('aria-valuetext', '32K')
    await expect(page.getByTestId('models-context-button')).toHaveText(/Context 32K/)
  })

  test('the density is one button, and pressed means compact', async ({ page }) => {
    await open(page)
    const toggle = page.getByTestId('density-toggle')
    await expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await expect(toggle).toHaveAttribute('title', 'Compact rows (D)')
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-pressed', 'true')
    await expect(page.locator('.ledger-table')).toHaveClass(/dk-table--compact/)
  })

  test('the library menu lists All, the sources and Manage libraries', async ({ page }) => {
    await open(page)
    await page.getByTestId('models-library-menu').click()
    await expect(page.getByTestId('library-all')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('manage-libraries')).toBeVisible()
    await page.getByTestId('manage-libraries').click()
    await expect(page.getByTestId('kind-libraries-panel')).toBeVisible()
  })
})

test.describe('Models toolbar - inspector and shortcuts', () => {
  test('the table has the full width until a model is selected', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 })
    await open(page)
    await expect(pane(page)).toHaveCount(0)
    const wide = await page.locator('.ledger__table-col').boundingBox()
    await rows(page).first().click()
    await expect(pane(page)).toBeVisible()
    const narrow = await page.locator('.ledger__table-col').boundingBox()
    expect(narrow.width).toBeLessThan(wide.width - 300)
    await page.keyboard.press('Escape')
    await expect(pane(page)).toHaveCount(0)
  })

  test('the legend is gone; the ? button lists the shortcuts', async ({ page }) => {
    await open(page)
    await expect(page.locator('.ledger-keys')).toHaveCount(0)
    await page.getByTestId('models-shortcuts-button').click()
    const list = page.getByTestId('models-shortcuts')
    await expect(list).toBeVisible()
    for (const word of ['search', 'move', 'install', 'density', 'close', 'show this list']) {
      await expect(list).toContainText(word)
    }
    await page.keyboard.press('Escape')
    await expect(list).toBeHidden()
  })

  test('the ? key opens the same list, and the other keys still work', async ({ page }) => {
    await open(page)
    await page.locator('body').click({ position: { x: 5, y: 5 } })
    await page.keyboard.press('?')
    await expect(page.getByTestId('models-shortcuts')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('models-shortcuts')).toBeHidden()
    await page.keyboard.press('d')
    await expect(page.getByTestId('density-toggle')).toHaveAttribute('aria-pressed', 'true')
    await page.keyboard.press('/')
    await expect(page.getByTestId('models-search')).toBeFocused()
  })

  test('Escape closes an open popover first, not the inspector under it', async ({ page }) => {
    await open(page, {}, '/app/models?model=qwen3-8b-instruct')
    await expect(pane(page)).toBeVisible()
    await openFilters(page)
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('models-filters-panel')).toBeHidden()
    await expect(pane(page)).toBeVisible()
  })
})

test.describe('Models toolbar - Installed', () => {
  test('Installed has the same toolbar: search, Filters with the state, density and Reload', async ({ page }) => {
    await mockLedger(page)
    await page.goto('/app/models?view=installed')
    await expect(page.getByTestId('installed-models-rail-item').first()).toBeVisible({ timeout: 15_000 })
    await expect(page.getByTestId('density-toggle')).toBeVisible()
    await expect(page.getByTestId('installed-reload')).toBeVisible()
    const panel = await openFilters(page)
    await panel.getByTestId('ledger-states').getByRole('button', { name: /Running/ }).click()
    await expect(page).toHaveURL(/state=running/)
    await expect(page.getByTestId('models-filters-count')).toHaveText('1')
    await closeFilters(page)
    await page.getByTestId('active-filter-state-running').click()
    await expect(page).not.toHaveURL(/state=/)
  })
})

test.describe('Models toolbar - phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the header is the title, the host chip and +; the switcher is full width', async ({ page }) => {
    await open(page)
    const add = page.getByTestId('models-add-menu')
    await expect(add).toHaveAccessibleName('Add model')
    const box = await add.boundingBox()
    expect(box.width).toBeGreaterThanOrEqual(44)
    expect(box.height).toBeGreaterThanOrEqual(44)
    const tabs = await page.getByTestId('models-tabs').boundingBox()
    expect(tabs.width).toBeGreaterThan(340)
    // Only the search and Filters stand in the toolbar.
    await expect(page.getByTestId('models-library-menu')).toHaveCount(0)
    await expect(page.getByTestId('models-context-button')).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  })

  test('Filters opens a bottom sheet with the library, the context and the switches', async ({ page }) => {
    await open(page)
    const button = page.getByTestId('models-filters-button')
    expect((await button.boundingBox()).height).toBeGreaterThanOrEqual(44)
    await button.click()
    const sheet = page.getByRole('dialog', { name: 'Filters' })
    await expect(sheet).toBeVisible()
    await expect(sheet).toHaveAttribute('aria-modal', 'true')
    await expect(sheet.getByTestId('models-library-menu')).toBeVisible()
    await expect(sheet.locator('#models-context-size')).toHaveAttribute('aria-valuetext', '8K')
    await expect(sheet.getByTestId('models-collapse-variants')).toBeVisible()
    await expect(sheet.getByTestId('density-toggle')).toBeAttached()
    const box = await sheet.boundingBox()
    expect(box.y + box.height).toBeGreaterThanOrEqual(843)
    await sheet.getByTestId('facet-chat').click()
    await expect(button).toHaveAccessibleName('Filters, 1 active')
    await sheet.getByTestId('models-filters-done').click()
    await expect(sheet).toHaveCount(0)
    await expect(page.getByTestId('active-filter-facet-chat')).toBeVisible()
  })
})
