import { test, expect } from './coverage-fixtures.js'
import { clusterNodes, mockSwarm } from './swarm-fixtures.js'

// The effective value of "unload idle models to make room" per node: from the
// cluster, or set on the node by an admin (override) or by the worker itself.
const EVICTION = {
  'n-edge': { allowed: true, source: 'override' },
  'n-gpu1': { allowed: false, source: 'cluster' },
  'n-gpu2': { allowed: false, source: 'override' },
  'n-gpu3': { allowed: true, source: 'cluster' },
}
const nodes = () => clusterNodes().map(node => (EVICTION[node.id] ? { ...node, distributed_memory_eviction: { ...EVICTION[node.id] } } : node))
const tag = (page, name) => page.getByTestId(`eviction-tag-${name}`)

async function open(page, options = {}) {
  const log = await mockSwarm(page, { nodes: nodes(), evictionCluster: false, ...options })
  await page.goto('/app/nodes')
  await expect(page.getByTestId('nodes-table')).toBeVisible({ timeout: 15_000 })
  return log
}

test.describe('Nodes: unload idle models to make room', () => {
  test('the list shows the effective value of each node, and where it comes from', async ({ page }) => {
    await open(page)
    await expect(tag(page, 'edge-cpu')).toHaveText('Allowed · this worker')
    await expect(tag(page, 'gpu-box-1')).toHaveText('Never · cluster')
    await expect(tag(page, 'gpu-box-2')).toHaveText('Never · this worker')
    await expect(tag(page, 'gpu-box-3')).toHaveText('Allowed · cluster')
    // An override is accented, an inherited value is neutral; an agent worker has none.
    await expect(tag(page, 'edge-cpu')).toHaveClass(/ui-tag--accent/)
    await expect(tag(page, 'gpu-box-1')).not.toHaveClass(/ui-tag--accent/)
    await expect(tag(page, 'agent-host')).toHaveCount(0)
    // The list only shows the value: the choice is in the panel.
    await expect(page.getByTestId('nodes-table').getByRole('radio')).toHaveCount(0)
    await expect(page.getByTestId('eviction-line')).toContainText('Off for the cluster.')
    await expect(page.getByTestId('eviction-line')).toContainText('2 nodes override it.')
  })

  for (const width of [1440, 1280, 1200]) {
    test(`tags and the column heading stay on one line at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 })
      await open(page)
      const heading = page.locator('.wk-head__evict')
      // Below 700px of roster width the columns fold into cards and the headings are hidden.
      const folded = !(await heading.isVisible())
      if (!folded) await expect(heading).toHaveText('Make room')
      const oneLine = async locator => (await locator.evaluate(el => el.getClientRects().length === 1 && el.scrollWidth <= el.clientWidth + 1 && el.getBoundingClientRect().height < 30))
      if (!folded) expect(await oneLine(heading)).toBe(true)
      for (const name of ['edge-cpu', 'gpu-box-1', 'gpu-box-2', 'gpu-box-3']) expect(await oneLine(tag(page, name))).toBe(true)
    })
  }

  test('the panel changes the value at once: Allow, Never, then Inherit clears it', async ({ page }) => {
    const log = await open(page)
    await page.locator('[data-row][data-entity="gpu-box-1"] .wk-row__main').click()
    const panel = page.getByTestId('node-eviction')
    await expect(panel).toBeVisible()
    const group = panel.getByRole('radiogroup', { name: 'Unload idle models to make room' })
    await expect(group.getByRole('radio', { name: 'Inherit' })).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('eviction-now')).toContainText('This node follows the cluster setting, which is off.')
    await expect(page.getByTestId('eviction-now')).toContainText('Cluster setting: Off')

    await group.getByRole('radio', { name: 'Allow' }).click()
    await expect(group.getByRole('radio', { name: 'Allow' })).toHaveAttribute('aria-checked', 'true')
    await expect(tag(page, 'gpu-box-1').first()).toHaveText('Allowed · this worker')
    await expect(page.getByTestId('eviction-now')).toContainText('although the cluster setting is off')
    await expect(page.getByText('Saved for gpu-box-1: Allow.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop()).toMatchObject({ path: '/api/nodes/n-gpu1/limits', body: { distributed_memory_eviction: 'allow' } })

    await group.getByRole('radio', { name: 'Never' }).click()
    await expect(page.locator('[data-row][data-entity="gpu-box-1"]').getByTestId('eviction-tag-gpu-box-1')).toHaveText('Never · this worker')
    await expect(page.getByText('Saved for gpu-box-1: Never.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'never' })

    await group.getByRole('radio', { name: 'Inherit' }).click()
    await expect(page.locator('[data-row][data-entity="gpu-box-1"]').getByTestId('eviction-tag-gpu-box-1')).toHaveText('Never · cluster')
    await expect(page.getByText('Saved for gpu-box-1: Inherit.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'inherit' })
  })

  test('the radio group takes one tab stop and the arrow keys choose', async ({ page }) => {
    const log = await open(page)
    await page.locator('[data-row][data-entity="gpu-box-1"] .wk-row__main').click()
    const group = page.getByTestId('node-eviction').getByRole('radiogroup')
    await expect(group.getByRole('radio', { name: 'Inherit' })).toHaveAttribute('tabindex', '0')
    await expect(group.getByRole('radio', { name: 'Allow' })).toHaveAttribute('tabindex', '-1')
    await group.getByRole('radio', { name: 'Inherit' }).focus()
    await page.keyboard.press('ArrowRight')
    await expect(group.getByRole('radio', { name: 'Allow' })).toHaveAttribute('aria-checked', 'true')
    await page.keyboard.press('End')
    await expect(group.getByRole('radio', { name: 'Never' })).toHaveAttribute('aria-checked', 'true')
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'never' })
  })

  test('the panel explains the three choices and says Never only blocks the make-room path', async ({ page }) => {
    await open(page)
    await page.locator('[data-row][data-entity="gpu-box-2"] .wk-row__main').click()
    const help = page.getByTestId('node-eviction').locator('details')
    await help.getByText('What do Inherit, Allow and Never mean?').click()
    await expect(help).toContainText('Follow the cluster setting.')
    await expect(help).toContainText('The Models kept loaded settings still apply on this node.')
    await expect(page.getByTestId('node-eviction').getByRole('radio', { name: 'Never' })).toHaveAttribute('aria-checked', 'true')
  })

  test('a failed save shows the error and leaves the choice as it was', async ({ page }) => {
    await open(page)
    await page.route('**/api/nodes/n-gpu1/limits', route => route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"store unavailable"}' }))
    await page.locator('[data-row][data-entity="gpu-box-1"] .wk-row__main').click()
    await page.getByTestId('node-eviction').getByRole('radio', { name: 'Allow' }).click()
    await expect(page.getByText(/Could not save for gpu-box-1/)).toBeVisible()
    await expect(page.getByTestId('node-eviction').getByRole('radio', { name: 'Inherit' })).toHaveAttribute('aria-checked', 'true')
  })

  test('the cluster switch on makes an inherited node allowed', async ({ page }) => {
    await open(page, { evictionCluster: true, nodes: nodes().map(node => (node.id === 'n-gpu1' ? { ...node, distributed_memory_eviction: { allowed: true, source: 'cluster' } } : node)) })
    await expect(tag(page, 'gpu-box-1')).toHaveText('Allowed · cluster')
    await expect(page.getByTestId('eviction-line')).toContainText('On for the cluster.')
  })

  test('a person who is not an administrator never reaches the page or the control', async ({ page }) => {
    const log = await mockSwarm(page, { nodes: nodes(), role: 'user' })
    await page.goto('/app/nodes')
    await expect(page.getByTestId('node-eviction')).toHaveCount(0)
    await expect(page.getByTestId('nodes-table')).toHaveCount(0)
    expect(log.filter(entry => entry.method === 'PUT')).toEqual([])
  })

  test('at phone width the list keeps one column with the tag and the panel is a sheet', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    const log = await open(page)
    const row = page.locator('[data-row][data-entity="gpu-box-2"]')
    await expect(tag(page, 'gpu-box-2')).toBeVisible()
    const box = await row.boundingBox()
    const tagBox = await tag(page, 'gpu-box-2').boundingBox()
    expect(tagBox.x + tagBox.width).toBeLessThanOrEqual(box.x + box.width + 1)
    await row.locator('.wk-row__main').click()
    const sheet = page.getByTestId('node-sheet')
    await expect(sheet).toBeVisible()
    await sheet.getByRole('radio', { name: 'Allow' }).click()
    await expect(page.getByText('Saved for gpu-box-2: Allow.')).toBeVisible()
    await expect(row.getByTestId('eviction-tag-gpu-box-2')).toHaveText('Allowed · this worker')
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'allow' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  })
})
