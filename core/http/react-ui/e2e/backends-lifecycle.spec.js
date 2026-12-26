import { test, expect } from './coverage-fixtures.js'
import { mockReadModel } from './operate-fixtures.js'

const catalogBackends = [
  {
    id: 'llama-cpp',
    name: 'llama-cpp',
    description: 'GGUF inference',
    installed: true,
    version: '1.0.0',
    isMeta: true,
    isAlias: false,
    isDevelopment: false,
    tags: ['chat'],
  },
  {
    id: 'llama-cpp-cuda12',
    name: 'llama-cpp-cuda12',
    description: 'CUDA variant',
    installed: true,
    version: '1.0.0',
    isAlias: true,
    isDevelopment: false,
    tags: ['chat'],
  },
  {
    id: 'llama-cpp-development',
    name: 'llama-cpp-development',
    description: 'Development build',
    installed: true,
    version: '1.1.0-dev',
    isMeta: true,
    isAlias: false,
    isDevelopment: true,
    tags: ['chat'],
  },
]

const installedBackends = [
  {
    Name: 'llama-cpp',
    IsSystem: false,
    Version: '1.0.0',
    Metadata: { version: '1.0.0', installed_at: '2026-08-15T12:00:00Z' },
  },
  {
    Name: 'llama-cpp-cuda12',
    IsSystem: false,
    Version: '1.0.0',
    Metadata: { version: '1.0.0' },
  },
  {
    Name: 'llama-cpp-development',
    IsSystem: false,
    Version: '1.1.0-dev',
    Metadata: { version: '1.1.0-dev' },
  },
]

const upgrades = {
  'llama-cpp': {
    backend_name: 'llama-cpp',
    installed_version: '1.0.0',
    available_version: '1.1.0',
  },
}

async function mockBackendLifecycle(page) {
  await mockReadModel(page, upgrades)
  await page.route('**/api/backends?*', route => route.fulfill({
    json: { backends: catalogBackends },
  }))
  await page.route('**/backends', route => {
    if (new URL(route.request().url()).pathname === '/backends') {
      return route.fulfill({ json: installedBackends })
    }
    return route.continue()
  })
  await page.route('**/api/nodes', route => route.fulfill({
    json: [{ id: 'worker-1', name: 'GPU worker', status: 'healthy', node_type: 'backend' }],
  }))
}

const backendRow = (page, name) => page.locator(`[data-entity="${name}"]`)

test.describe('Backends lifecycle page', () => {
  test.beforeEach(async ({ page }) => {
    await mockBackendLifecycle(page)
  })

  for (const selectLibrary of [true, false]) {
    const scope = selectLibrary ? 'the selected library' : 'All libraries'
    test(`a custom library can be searched from ${scope} and installed by source and version`, async ({ page }) => {
      await page.route('**/api/features', route => route.fulfill({ json: { backend_install: true } }))
      await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: false, staticApiKeyRequired: false } }))
      await page.route('**/api/operations', route => route.fulfill({ json: [] }))
      await page.route('**/api/branding', route => route.fulfill({ json: {} }))
      const source = { id: 'user-library', name: 'Lab builds', kind: 'backend', enabled: true }
      const entry = { kind: 'backend', sourceId: source.id, id: 'lab-cpu', version: 'v2', digest: 'sha256:abc' }
      await page.route('**/api/library/sources', route => route.fulfill({ json: { sources: [source] } }))
      await page.route('**/api/addons/dispatch', route => {
        const request = route.request().postDataJSON()
        if (request.action !== 'catalog-search' || request.arguments.kind !== 'backend') return route.fallback()
        expect(request.arguments.sourceId).toBe(source.id)
        return route.fulfill({ json: { payload: { releases: [entry], total: 1 } } })
      })
      const installs = []
      await page.route('**/backends/library/install', route => {
        installs.push(route.request().postDataJSON())
        return route.fulfill({ json: { id: 'library-job' } })
      })
      await page.route('**/backends/jobs/library-job', route => route.fulfill({ json: { processed: true } }))
      await page.goto('/app/backends')
      await expect(backendRow(page, 'llama-cpp')).toBeVisible()
      if (selectLibrary) {
        await page.getByTestId('backends-filters').click()
        await page.getByRole('radio', { name: source.name }).check()
        await page.keyboard.press('Escape')
        await expect(backendRow(page, 'llama-cpp')).toHaveCount(0)
      } else {
        await page.getByLabel('Search backends', { exact: true }).fill('lab')
        await expect(backendRow(page, 'llama-cpp')).toBeVisible()
      }
      await expect(backendRow(page, entry.id).getByTestId('backend-library')).toBeVisible()
      expect(installs).toEqual([])
      await backendRow(page, entry.id).getByRole('button', { name: 'Install lab-cpu' }).click()
      await expect.poll(() => installs).toEqual([{ sourceId: source.id, name: entry.id, version: entry.version }])
      if (selectLibrary) {
        await page.getByRole('button', { name: 'Remove filter: Lab builds' }).click()
      } else {
        await page.getByLabel('Search backends', { exact: true }).fill('')
      }
      await expect(backendRow(page, entry.id)).toHaveCount(0)
      await expect(backendRow(page, 'llama-cpp')).toBeVisible()
    })
  }

  test('defaults invalid or absent views to Catalog and switches to Installed', async ({ page }) => {
    await page.goto('/app/backends')

    const catalog = page.getByRole('link', { name: 'Catalog', exact: true })
    const installed = page.getByRole('link', { name: 'Installed', exact: true })
    await expect(catalog).toHaveAttribute('aria-current', 'page')
    await expect(installed).not.toHaveAttribute('aria-current', 'page')

    await page.goto('/app/backends?view=unknown')

    await expect(catalog).toHaveAttribute('aria-current', 'page')
    await expect(installed).not.toHaveAttribute('aria-current', 'page')

    await installed.click()
    await expect(page).toHaveURL(/[?&]view=installed(?:&|$)/)
    await expect(installed).toHaveAttribute('aria-current', 'page')
    await expect(backendRow(page, 'llama-cpp')).toBeVisible()

    await page.getByRole('textbox', { name: /search installed backends/i }).fill('llama')
    await expect(page).toHaveURL(/[?&]q=llama(?:&|$)/)
    // The state filter is in the Filters menu.
    await page.getByTestId('backends-filters').click()
    await page.getByRole('radio', { name: /user/i }).check()
    await expect(page).toHaveURL(/[?&]state=user(?:&|$)/)
  })

  test('restores Installed search, state, selection, and target-node scope from the URL', async ({ page }) => {
    await page.goto('/app/backends?view=installed&q=llama&state=upgradable&backend=llama-cpp&target=worker-1')

    await expect(page.getByRole('link', { name: 'Installed', exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByRole('textbox', { name: /search installed backends/i })).toHaveValue('llama')
    // The state from the URL shows as an active filter and is the checked option.
    await expect(page.getByRole('button', { name: 'Remove filter: Updates' })).toBeVisible()
    await page.getByTestId('backends-filters').click()
    await expect(page.getByRole('radio', { name: /updates/i })).toBeChecked()
    await page.keyboard.press('Escape')
    // The open row is the one in the URL.
    await expect(backendRow(page, 'llama-cpp')).toHaveAttribute('data-selected', 'true')
    await expect(page.locator('[data-testid="backends-installed-pane"]')).toContainText('v1.1.0')
    await expect(page).toHaveURL(/[?&]target=worker-1(?:&|$)/)

    await page.getByRole('link', { name: 'Catalog', exact: true }).click()
    await expect(page).toHaveURL(/[?&]target=worker-1(?:&|$)/)
    await expect(page.getByText(/installing only on GPU worker/i)).toBeVisible()
    // The row opened from the URL; a click closes it and a second one opens it.
    // Neither touches the scope.
    await backendRow(page, 'llama-cpp').click()
    await expect(page).not.toHaveURL(/[?&]backend=/)
    await expect(page).toHaveURL(/[?&]target=worker-1(?:&|$)/)
    await backendRow(page, 'llama-cpp').click()
    await expect(page).toHaveURL(/[?&]backend=llama-cpp(?:&|$)/)
    await expect(page).toHaveURL(/[?&]target=worker-1(?:&|$)/)
  })

  test('keeps Upgrade and Reinstall on the same upgradable backend', async ({ page }) => {
    let reinstallRequests = 0
    await page.route('**/api/backends/install/llama-cpp', route => {
      reinstallRequests += 1
      return route.fulfill({ json: { status: 'ok' } })
    })
    await page.goto('/app/backends?view=installed&backend=llama-cpp')

    // Update is the row's action (the open row no longer repeats it).
    await expect(backendRow(page, 'llama-cpp').getByRole('link', { name: 'Review the update of llama-cpp' })).toBeVisible()
    await page.getByRole('button', { name: 'Actions for llama-cpp', exact: true }).click()
    const reinstall = page.getByRole('menuitem', { name: 'Reinstall backend' })
    await expect(reinstall).toBeVisible()
    await reinstall.click()
    await expect.poll(() => reinstallRequests).toBe(1)
  })

  test('keeps Reinstall beside Upgrade for an installed backend in Catalog', async ({ page }) => {
    await page.goto('/app/backends?view=catalog&backend=llama-cpp')

    // The same row actions as in Installed: Update in the row, Reinstall and
    // Delete in its menu.
    await expect(backendRow(page, 'llama-cpp').getByRole('link', { name: 'Review the update of llama-cpp' })).toBeVisible()
    await page.getByRole('button', { name: 'Actions for llama-cpp', exact: true }).click()
    await expect(page.getByRole('menuitem', { name: 'Reinstall backend' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Delete backend' })).toBeVisible()
  })

  test('shows a backend action failure inline with the selected backend', async ({ page }) => {
    await page.route('**/api/backends/install/llama-cpp', route => route.fulfill({
      status: 500,
      json: { error: 'registry unavailable' },
    }))
    await page.goto('/app/backends?view=installed&backend=llama-cpp')

    await page.getByRole('button', { name: 'Actions for llama-cpp', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Reinstall backend' }).click()

    const detail = page.locator('[data-testid="backends-installed-pane"]')
    await expect(detail.getByRole('alert')).toContainText('registry unavailable')
  })

  test('refetches term-sensitive Catalog results after Installed changes and browser history', async ({ page }) => {
    const requestedTerms = []
    const visionBackend = {
      id: 'vision-cpp',
      name: 'vision-cpp',
      description: 'Vision inference',
      installed: false,
      isMeta: true,
      isAlias: false,
      isDevelopment: false,
      tags: ['vision'],
    }
    await page.route('**/api/backends?*', route => {
      const term = new URL(route.request().url()).searchParams.get('term') || ''
      requestedTerms.push(term)
      const backends = term === 'vision'
        ? [visionBackend]
        : term === 'llama'
          ? [catalogBackends[0]]
          : catalogBackends
      return route.fulfill({ json: { backends } })
    })

    await page.goto('/app/backends?view=catalog&q=llama')
    await expect.poll(() => requestedTerms.at(-1)).toBe('llama')
    await expect(backendRow(page, 'llama-cpp')).toBeVisible()

    await page.getByRole('link', { name: 'Installed', exact: true }).click()
    await page.getByRole('textbox', { name: /search installed backends/i }).fill('vision')
    await page.getByRole('link', { name: 'Catalog', exact: true }).click()
    await expect.poll(() => requestedTerms.at(-1)).toBe('vision')
    await expect(backendRow(page, 'vision-cpp')).toBeVisible()

    await page.goBack()
    await expect(page.getByRole('link', { name: 'Installed', exact: true })).toHaveAttribute('aria-current', 'page')
    await page.goBack()
    await expect(page.getByRole('link', { name: 'Catalog', exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(page.getByPlaceholder(/search backends/i)).toHaveValue('llama')
    await expect.poll(() => requestedTerms.at(-1)).toBe('llama')
    await expect(backendRow(page, 'llama-cpp')).toBeVisible()
    await expect(backendRow(page, 'vision-cpp')).toHaveCount(0)
  })

  test('keeps variants and development builds opt-in', async ({ page }) => {
    await page.goto('/app/backends?view=installed')

    await expect(backendRow(page, 'llama-cpp')).toBeVisible()
    await expect(backendRow(page, 'llama-cpp-cuda12')).toHaveCount(0)
    await expect(backendRow(page, 'llama-cpp-development')).toHaveCount(0)

    // Both are in the Filters menu, each with the number it hides.
    await page.getByTestId('backends-filters').click()
    await expect(page.getByRole('checkbox', { name: /variant builds 1/i })).not.toBeChecked()
    await page.getByRole('checkbox', { name: /variant builds/i }).check()
    await page.getByRole('checkbox', { name: /development builds 1/i }).check()
    await expect(backendRow(page, 'llama-cpp-cuda12')).toBeVisible()
    await expect(backendRow(page, 'llama-cpp-development')).toBeVisible()
  })

  test('preserves confirmation before deleting an installed backend', async ({ page }) => {
    let deleteRequests = 0
    await page.route('**/api/backends/system/delete/llama-cpp', route => {
      deleteRequests += 1
      return route.fulfill({ json: { status: 'ok' } })
    })
    await page.goto('/app/backends?view=installed&backend=llama-cpp')

    await page.getByRole('button', { name: 'Actions for llama-cpp', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Delete backend' }).click()
    await expect(page.getByRole('alertdialog')).toContainText('Delete backend llama-cpp?')
    expect(deleteRequests).toBe(0)

    await page.getByRole('button', { name: 'Delete', exact: true }).click()
    await expect.poll(() => deleteRequests).toBe(1)
  })

  test('on a phone a backend opens in place and closes again, with its action in reach', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 800 })
    await page.goto('/app/backends?view=installed')

    const backend = backendRow(page, 'llama-cpp')
    await expect(backend).toBeVisible()
    // The row is a card: name, state and the action, no sideways scroll.
    await expect(backend.getByRole('link', { name: 'Review the update of llama-cpp' })).toBeVisible()
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(1)

    await backend.click()
    await expect(backend).toHaveAttribute('data-selected', 'true')
    await expect(page.locator('[data-testid="backends-installed-pane"]')).toContainText('v1.1.0')
    await expect(backend).toBeVisible()

    await backend.getByRole('button', { name: /Hide details for llama-cpp/ }).click()
    await expect(page.locator('[data-testid="backends-installed-pane"]')).toHaveCount(0)
  })
})
