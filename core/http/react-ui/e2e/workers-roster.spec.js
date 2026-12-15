import { test, expect } from './coverage-fixtures.js'
import { clusterNodes, clusterSettingsFixture, mockSwarm } from './swarm-fixtures.js'
import { mockSplit, splitWorkers } from './split-fixtures.js'
import { mockReadModel } from './operate-fixtures.js'

// The Workers roster: one list of every machine of the cluster, a connection
// that fails said under its status, the health of each connection on the page
// of the worker, the connectivity pill, the summary strip and the cluster
// settings button. Every call is stubbed.

const row = (page, name) => page.locator(`[data-row][data-entity="${name}"]`)
const status = (page, name) => row(page, name).getByTestId('row-status')
const connections = async (page, id) => {
  await page.goto(`/app/nodes/${id}?tab=settings`)
  const panel = page.getByTestId('inspector-connections')
  await expect(panel).toBeVisible({ timeout: 15_000 })
  return panel.getByTestId('route-health')
}

test.describe('Workers: the header and the strip', () => {
  test('shows the connectivity of the frontends, the two buttons and the summary strip', async ({ page }) => {
    await mockSwarm(page)
    await page.goto('/app/nodes')
    await expect(page.getByRole('heading', { name: 'Workers', level: 1 })).toBeVisible({ timeout: 15_000 })
    await expect(page.getByTestId('connectivity-pill')).toHaveText('NATS connected · 2 frontends')
    await expect(page.getByRole('button', { name: 'Cluster settings' })).toBeVisible()
    await expect(page.getByTestId('add-worker')).toHaveAttribute('href', '/app/nodes/add')
    // The big transport block is gone from the top of the page.
    await expect(page.getByTestId('cluster-transport')).toHaveCount(0)
    const strip = page.locator('dl[aria-label="Fleet summary"]')
    await expect(strip).toContainText('Workers online')
    await expect(strip).toContainText('of 5')
    await expect(strip).toContainText('Models loaded')
    await expect(strip).toContainText('In flight')
    await expect(strip).toContainText('Needs attention')
    await expect(strip).toContainText('1 offline')
  })

  test('says PostgreSQL when the frontend broadcasts over it, and shows no pill when the cluster routes are off', async ({ page }) => {
    await mockSwarm(page, { cluster: clusterSettingsFixture({ bus: { bus: 'postgres', nats_configured: false, nats_connected: false }, replicas: [] }) })
    await page.goto('/app/nodes')
    await expect(page.getByTestId('connectivity-pill')).toHaveText('PostgreSQL', { timeout: 15_000 })
    const off = await page.context().newPage()
    await mockSwarm(off, { clusterStatus: 503 })
    await off.goto('/app/nodes')
    await expect(off.getByTestId('swarm-nodes')).toBeVisible({ timeout: 15_000 })
    await expect(off.getByTestId('connectivity-pill')).toHaveCount(0)
  })
})

test.describe('Workers: the connections of each worker', () => {
  test('the list says a connection only when it fails, and why', async ({ page }) => {
    await mockSwarm(page)
    await page.goto('/app/nodes')
    await expect(row(page, 'edge-cpu')).toBeVisible({ timeout: 15_000 })
    await expect(status(page, 'edge-cpu')).toHaveText(/^Healthy\s*$/)
    await expect(page.getByTestId('conn-chip')).toHaveCount(0)
    // A machine that stopped answering says when it was seen.
    await expect(status(page, 'gpu-box-2')).toContainText('seen 4 min ago')
  })

  test('the page of a worker shows each connection with its weight and health, and the labels', async ({ page }) => {
    await mockSwarm(page)
    const routes = await connections(page, 'n-edge')
    await expect(routes).toHaveCount(2)
    await expect(routes.nth(0)).toContainText('NATS')
    await expect(routes.nth(0)).toContainText('Live')
    await expect(routes.nth(0)).toContainText('Weight 100')
    await expect(routes.nth(1)).toContainText('WebSocket')
    await expect(routes.nth(1)).toContainText('Weight 50')
    await expect(page.getByText('role=edge')).toBeVisible()
    await expect(page.getByRole('region', { name: 'Running models' })).toContainText('bge-m3')
    const down = await connections(page, 'n-gpu2')
    await expect(down.first()).toContainText('no recent report from the worker')
    await expect(down.first()).toContainText('Down')
  })

  test('a P2P worker says its path, a limited relay is marked, and nothing reported says so', async ({ page }) => {
    const [agent, edge, gpu1, gpu2, gpu3] = clusterNodes()
    const p2p = (node, over) => ({ ...node, address: '', peer_id: '12D3KooWLp7mQe3Vx2cYpTzS8mFJuX3aWbLdQe5Gh6iKo2Qd', route_state: [{ route: 'heartbeat', state: 'live' }, { route: 'tunnel', transport: 'p2p', state: 'live' }], ...over })
    await mockSwarm(page, {
      nodes: [
        { ...agent, route_state: undefined, attached: undefined },
        p2p(edge, { tunnel_path: 'relayed', tunnel_limited: true }),
        p2p(gpu1, { tunnel_path: 'hole_punched' }),
        p2p(gpu2, { tunnel_path: 'direct' }),
        gpu3,
      ],
    })
    await connections(page, 'n-agent')
    await expect(page.getByTestId('inspector-connections')).toContainText('has not reported a connection yet')
    const relayed = await connections(page, 'n-edge')
    await expect(relayed.filter({ hasText: 'P2P' })).toContainText('relayed')
    await expect(relayed.filter({ hasText: 'P2P' })).toContainText('Limited')
    await expect(await connections(page, 'n-gpu1')).toContainText(['hole-punched'])
    await expect((await connections(page, 'n-gpu2')).filter({ hasText: 'P2P' })).toContainText('direct')
    await expect(page.getByTestId('inspector-connections')).toContainText('12D3KooW')
  })

  test('a model-split worker is a row of the same roster, marked as such, with its P2P path on its page', async ({ page }) => {
    await mockSwarm(page)
    await mockSplit(page)
    await page.goto('/app/nodes')
    const mac = page.getByTestId('split-worker-w-mac')
    await expect(mac).toBeVisible({ timeout: 15_000 })
    await expect(mac.getByTestId('split-mark')).toHaveText('split')
    await expect(page.locator('[data-row]')).toHaveCount(5 + splitWorkers().length)
    // They count in the chips and the strip like any worker.
    await expect(page.getByRole('button', { name: /^All/ })).toContainText('8')
    await expect(page.getByTestId('split-workers')).toHaveCount(0)
    await mac.getByRole('link').click()
    await expect(page.getByTestId('split-detail').getByTestId('conn-chip')).toContainText('P2P hole-punched · 9 ms')
  })
})

test.describe('Workers: acting on a worker', () => {
  test('approves a pending worker from its row without leaving the list', async ({ page }) => {
    const log = []
    await mockSwarm(page, { log })
    await page.goto('/app/nodes')
    await row(page, 'gpu-box-3').getByRole('button', { name: 'Approve gpu-box-3' }).click()
    await expect.poll(() => log.filter(entry => entry.path === '/api/nodes/n-gpu3/approve').length).toBe(1)
    await expect(page).toHaveURL(/\/app\/nodes$/)
  })

  test('offers the backend update of the worker that drifted on its page, and asks first', async ({ page }) => {
    await mockSwarm(page)
    await mockReadModel(page, { 'llama-cpp': { backend_name: 'llama-cpp', installed_version: '0.9.4', available_version: '0.9.7', node_drift: [{ node_id: 'n-gpu1' }] } })
    await page.goto('/app/nodes/n-edge')
    await expect(page.getByRole('heading', { name: 'edge-cpu' })).toBeVisible({ timeout: 15_000 })
    await expect(page.getByTestId('detail-update')).toHaveCount(0)
    await page.goto('/app/nodes/n-gpu1')
    await page.getByTestId('detail-update').click()
    const dialog = page.getByTestId('node-update-dialog')
    await expect(dialog.getByTestId('node-update-item')).toHaveCount(1)
    await expect(dialog).toContainText('gpu-box-1')
  })
})

test.describe('Workers: the cluster settings button and light and dark', () => {
  for (const theme of ['light', 'dark']) {
    test(`the roster and the sheet read in ${theme}`, async ({ page }) => {
      await mockSwarm(page)
      await page.goto('/app/nodes')
      await page.evaluate(value => document.documentElement.setAttribute('data-theme', value), theme)
      const word = status(page, 'gpu-box-2').locator('.wk-status__word')
      await expect(word).toBeVisible({ timeout: 15_000 })
      // A state is readable: its text is not the colour of the page.
      const colours = await word.evaluate(el => {
        const style = getComputedStyle(el)
        return { color: style.color, background: getComputedStyle(document.body).backgroundColor }
      })
      expect(colours.color).not.toBe(colours.background)
      await page.getByTestId('cluster-settings-open').click()
      await expect(page.getByTestId('cluster-sheet')).toBeVisible()
    })
  }
})

test.describe('Workers: a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('has no horizontal scroll, and a row opens the page of the worker', async ({ page }) => {
    await mockSwarm(page)
    await mockSplit(page)
    await page.goto('/app/nodes')
    await expect(row(page, 'gpu-box-1')).toBeVisible({ timeout: 15_000 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
    const list = page.getByTestId('nodes-table')
    expect(await list.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
    await row(page, 'gpu-box-1').getByRole('link', { name: 'gpu-box-1' }).click()
    await expect(page.getByTestId('node-detail')).toContainText('gpu-box-1')
  })
})
