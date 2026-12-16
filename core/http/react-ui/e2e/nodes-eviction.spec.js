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

// The panel is on the Settings tab of the page of a worker.
async function openSettings(page, id, options = {}) {
  const log = await mockSwarm(page, { nodes: nodes(), evictionCluster: false, ...options })
  await page.goto(`/app/nodes/${id}?tab=settings`)
  await expect(page.getByTestId('node-eviction')).toBeVisible({ timeout: 15_000 })
  return log
}

async function open(page, options = {}) {
  const log = await mockSwarm(page, { nodes: nodes(), evictionCluster: false, ...options })
  await page.goto('/app/nodes')
  await expect(page.getByTestId('nodes-table')).toBeVisible({ timeout: 15_000 })
  return log
}

test.describe('Nodes: unload idle models to make room', () => {
  test('the list tags only the workers that differ from the cluster, with one line for the cluster', async ({ page }) => {
    await open(page)
    const mark = name => page.locator(`[data-row][data-entity="${name}"]`).getByTestId('row-eviction')
    await expect(mark('edge-cpu')).toHaveText('unloads')
    // A choice of its own that agrees with the cluster, and an inherited one, are not tagged.
    for (const name of ['gpu-box-1', 'gpu-box-2', 'gpu-box-3', 'agent-host']) await expect(mark(name)).toHaveCount(0)
    await expect(page.getByTestId('nodes-table').getByRole('radio')).toHaveCount(0)
    await expect(page.getByTestId('eviction-line')).toContainText('Off for the cluster.')
    await expect(page.getByTestId('eviction-line')).toContainText('2 nodes override it.')
  })

  test('a worker that never unloads is tagged when the cluster does', async ({ page }) => {
    await open(page, { evictionCluster: true })
    await expect(page.locator('[data-row][data-entity="gpu-box-2"]').getByTestId('row-eviction')).toHaveText('keeps')
    await expect(page.getByTestId('eviction-line')).toContainText('On for the cluster.')
  })

  test('the page of each worker shows the value in force and where it comes from', async ({ page }) => {
    await openSettings(page, 'n-edge')
    await expect(tag(page, 'edge-cpu')).toHaveText('Allowed · this worker')
    await expect(tag(page, 'edge-cpu')).toHaveClass(/ui-tag--accent/)
    await page.goto('/app/nodes/n-gpu1?tab=settings')
    await expect(tag(page, 'gpu-box-1')).toHaveText('Never · cluster')
    await expect(tag(page, 'gpu-box-1')).not.toHaveClass(/ui-tag--accent/)
  })

  test('the panel changes the value at once: Allow, Never, then Inherit clears it', async ({ page }) => {
    const log = await openSettings(page, 'n-gpu1')
    const panel = page.getByTestId('node-eviction')
    await expect(panel).toBeVisible()
    const group = panel.getByRole('radiogroup', { name: 'Unload idle models to make room' })
    await expect(group.getByRole('radio', { name: 'Inherit' })).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('eviction-now')).toContainText('This node follows the cluster setting, which is off.')
    await expect(page.getByTestId('eviction-now')).toContainText('Cluster setting: Off')

    await group.getByRole('radio', { name: 'Allow' }).click()
    await expect(group.getByRole('radio', { name: 'Allow' })).toHaveAttribute('aria-checked', 'true')
    await expect(tag(page, 'gpu-box-1')).toHaveText('Allowed · this worker')
    await expect(page.getByTestId('eviction-now')).toContainText('although the cluster setting is off')
    await expect(page.getByText('Saved for gpu-box-1: Allow.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop()).toMatchObject({ path: '/api/nodes/n-gpu1/limits', body: { distributed_memory_eviction: 'allow' } })

    await group.getByRole('radio', { name: 'Never' }).click()
    await expect(tag(page, 'gpu-box-1')).toHaveText('Never · this worker')
    await expect(page.getByText('Saved for gpu-box-1: Never.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'never' })

    await group.getByRole('radio', { name: 'Inherit' }).click()
    await expect(tag(page, 'gpu-box-1')).toHaveText('Never · cluster')
    await expect(page.getByText('Saved for gpu-box-1: Inherit.')).toBeVisible()
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'inherit' })
  })

  test('the radio group takes one tab stop and the arrow keys choose', async ({ page }) => {
    const log = await openSettings(page, 'n-gpu1')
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
    await openSettings(page, 'n-gpu2')
    const help = page.getByTestId('node-eviction').locator('details')
    await help.getByText('What do Inherit, Allow and Never mean?').click()
    await expect(help).toContainText('Follow the cluster setting.')
    await expect(help).toContainText('The Models kept loaded settings still apply on this node.')
    await expect(page.getByTestId('node-eviction').getByRole('radio', { name: 'Never' })).toHaveAttribute('aria-checked', 'true')
  })

  test('a failed save shows the error and leaves the choice as it was', async ({ page }) => {
    await openSettings(page, 'n-gpu1')
    await page.route('**/api/nodes/n-gpu1/limits', route => route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"store unavailable"}' }))
    await page.getByTestId('node-eviction').getByRole('radio', { name: 'Allow' }).click()
    await expect(page.getByText(/Could not save for gpu-box-1/)).toBeVisible()
    await expect(page.getByTestId('node-eviction').getByRole('radio', { name: 'Inherit' })).toHaveAttribute('aria-checked', 'true')
  })

  test('the cluster switch on makes an inherited node allowed', async ({ page }) => {
    await openSettings(page, 'n-gpu1', { evictionCluster: true, nodes: nodes().map(node => (node.id === 'n-gpu1' ? { ...node, distributed_memory_eviction: { allowed: true, source: 'cluster' } } : node)) })
    await expect(tag(page, 'gpu-box-1')).toHaveText('Allowed · cluster')
    await expect(page.getByTestId('eviction-now')).toContainText('Cluster setting: On')
  })

  test('a person who is not an administrator never reaches the page or the control', async ({ page }) => {
    const log = await mockSwarm(page, { nodes: nodes(), role: 'user' })
    await page.goto('/app/nodes')
    await expect(page.getByTestId('node-eviction')).toHaveCount(0)
    await expect(page.getByTestId('nodes-table')).toHaveCount(0)
    expect(log.filter(entry => entry.method === 'PUT')).toEqual([])
  })

  test('at phone width the row keeps its tag inside and the panel is on the page', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    const log = await open(page)
    const row = page.locator('[data-row][data-entity="edge-cpu"]')
    const mark = row.getByTestId('row-eviction')
    await expect(mark).toBeVisible()
    const box = await row.boundingBox()
    const tagBox = await mark.boundingBox()
    expect(tagBox.x + tagBox.width).toBeLessThanOrEqual(box.x + box.width + 1)
    await page.goto('/app/nodes/n-gpu2?tab=settings')
    const panel = page.getByTestId('node-eviction')
    await panel.getByRole('radio', { name: 'Allow' }).click()
    await expect(page.getByText('Saved for gpu-box-2: Allow.')).toBeVisible()
    await expect(tag(page, 'gpu-box-2')).toHaveText('Allowed · this worker')
    expect(log.filter(entry => entry.method === 'PUT').pop().body).toEqual({ distributed_memory_eviction: 'allow' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  })
})
