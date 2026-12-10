import { test, expect } from './coverage-fixtures.js'
import { mockSwarm, GB } from './swarm-fixtures.js'
import { mockOperate } from './operate-fixtures.js'
import { historyAnswer, localTelemetry, telemetryHistory, telemetryNodes, telemetryReplicas } from './telemetry-fixtures.js'

// The optional readings a worker reports: tokens per second, GPU use, power
// and temperature. Every one may be absent. A value that is absent shows an
// en dash (never zero), a tile or column that no worker reports is not drawn,
// and colour appears only with a threshold word. Every call is stubbed.

const DASH = '–'
const row = (page, name) => page.locator(`[data-row][data-entity="${name}"]`)

async function openList(page, kind = 'full', extra = {}) {
  const polls = []
  await mockSwarm(page, {
    nodes: telemetryNodes(kind), replicas: telemetryReplicas(kind), history: telemetryHistory(kind), onHistory: id => polls.push(id), ...extra,
  })
  await page.goto('/app/nodes')
  await expect(page.getByTestId('nodes-table')).toBeVisible({ timeout: 15_000 })
  return polls
}

async function openDetail(page, kind = 'full', { id = 'n-gpu1', nodes, history } = {}) {
  const polls = []
  const list = nodes || telemetryNodes(kind)
  await mockSwarm(page, {
    nodes: list, replicas: telemetryReplicas(kind), history: history || telemetryHistory(kind), onHistory: nid => polls.push(nid),
    nodeModels: { [id]: telemetryReplicas(kind).filter(r => r.node_id === id) },
  })
  await page.goto(`/app/nodes/${id}`)
  await expect(page.getByTestId('node-detail')).toBeVisible({ timeout: 15_000 })
  return polls
}

test.describe('Workers overview: telemetry present', () => {
  test('the strip totals the rate and the power of the workers that report them', async ({ page }) => {
    await openList(page, 'full')
    const strip = page.locator('dl[aria-label="Fleet summary"]')
    await expect(strip).toContainText('Throughput')
    await expect(strip).toContainText('161')
    await expect(strip).toContainText('tok/s')
    await expect(strip).toContainText('GPU power draw')
    await expect(strip).toContainText('338')
    await expect(strip).toContainText('1 of 4 report')
    await expect(strip).toContainText('2.4 W per tok/s')
    // Power is the worker's own reading, and the label says so.
    await expect(strip).toContainText("Worker's own reading")
    // The sum of the last hour is drawn, and its drawing is hidden from assistive tech.
    const graph = strip.getByTestId('sparkline')
    await expect(graph).toHaveCount(1)
    await expect(graph.locator('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  test('the totals of the fleet summary win over the sums of the page', async ({ page }) => {
    await openList(page, 'full', { summary: { total_tokens_per_second: 500, total_power_watts: 900, power_reporting_nodes: 3, nodes: 4 } })
    const strip = page.locator('dl[aria-label="Fleet summary"]')
    await expect(strip).toContainText('500')
    await expect(strip).toContainText('900')
    await expect(strip).toContainText('3 of 4 report')
  })

  test('a row shows its rate with a graph, its GPU use and its power; a worker that lacks a value shows a dash', async ({ page }) => {
    await openList(page, 'full')
    const full = row(page, 'gpu-box-1')
    await expect(full.getByTestId('row-tps')).toContainText('142')
    await expect(full.getByTestId('row-tps').getByTestId('sparkline')).toHaveCount(1)
    await expect(full.getByTestId('row-gpu')).toContainText('94%')
    await expect(full.getByTestId('row-power')).toContainText('338 W')
    // This worker reports a rate and nothing else.
    const rateOnly = row(page, 'edge-cpu')
    await expect(rateOnly.getByTestId('row-tps')).toContainText('18.2')
    await expect(rateOnly.getByTestId('row-gpu')).toHaveText(new RegExp(`${DASH}$`))
    await expect(rateOnly.getByTestId('row-power')).toHaveText(new RegExp(`${DASH}$`))
    // A worker that reports nothing, and a worker that is down (its old numbers are not shown).
    for (const name of ['agent-host', 'gpu-box-2', 'gpu-box-3']) {
      for (const cell of ['row-tps', 'row-gpu', 'row-power']) await expect(row(page, name).getByTestId(cell)).toHaveText(new RegExp(`${DASH}$`))
      await expect(row(page, name).getByTestId('row-tps').getByTestId('sparkline')).toHaveCount(0)
    }
  })

  test('the inspector shows throughput, power, GPU and VRAM, the last hour and the rate of each loaded model', async ({ page }) => {
    await openList(page, 'full')
    await row(page, 'gpu-box-1').locator('.wk-row__main').click()
    const insp = page.getByTestId('node-inspector')
    await expect(insp.getByTestId('insp-throughput')).toContainText('142 tok/s')
    await expect(insp.getByTestId('insp-power')).toContainText('338 W')
    await expect(insp.getByTestId('insp-power')).toContainText("Worker's own reading")
    await expect(insp.getByTestId('insp-gpu')).toContainText('94%')
    await expect(insp.getByTestId('insp-gpu')).toContainText('71 °C')
    await expect(insp.getByTestId('insp-memory')).toContainText('VRAM')
    await expect(insp.getByTestId('insp-history').getByTestId('sparkline')).toHaveCount(1)
    const models = insp.getByTestId('insp-model-tps')
    await expect(models.nth(0)).toContainText('98.2 tok/s')
    await expect(models.nth(1)).toContainText(DASH)
  })
})

test.describe('Workers overview: telemetry absent', () => {
  test('no worker reports anything, so there is no tile, no column and no history read', async ({ page }) => {
    const polls = await openList(page, 'none')
    const strip = page.locator('dl[aria-label="Fleet summary"]')
    await expect(strip).toContainText('Workers online')
    await expect(strip).not.toContainText('Throughput')
    await expect(strip).not.toContainText('GPU power draw')
    await expect(page.getByTestId('nodes-table')).not.toHaveAttribute('data-tele', '')
    await expect(page.getByTestId('row-tps')).toHaveCount(0)
    await row(page, 'gpu-box-1').locator('.wk-row__main').click()
    const insp = page.getByTestId('node-inspector')
    await expect(insp.getByTestId('insp-memory')).toBeVisible()
    for (const id of ['insp-throughput', 'insp-power', 'insp-gpu', 'insp-history', 'insp-model-tps']) await expect(insp.getByTestId(id)).toHaveCount(0)
    expect(polls).toEqual([])
  })

  test('the worker page draws only the VRAM tile, and no zero stands in for a reading', async ({ page }) => {
    await openDetail(page, 'none')
    await expect(page.getByTestId('tile-vram')).toBeVisible()
    for (const id of ['tile-throughput', 'tile-power', 'tile-gpu']) await expect(page.getByTestId(id)).toHaveCount(0)
    await expect(page.getByRole('columnheader', { name: 'tok/s' })).toHaveCount(0)
  })
})

test.describe('Workers: partial telemetry', () => {
  test('the strip, the rows and the inspector show a dash where one value is missing', async ({ page }) => {
    await openList(page, 'partial')
    const strip = page.locator('dl[aria-label="Fleet summary"]')
    await expect(strip).toContainText('96.5')
    await expect(strip).toContainText('GPU power draw')
    await expect(strip).toContainText('41')
    await expect(strip).toContainText('1 of 4 report')
    // No worker reports both, so no watts per token is worked out.
    await expect(strip).not.toContainText('W per tok/s')
    await expect(row(page, 'gpu-box-1').getByTestId('row-tps')).toContainText('96.5')
    await expect(row(page, 'gpu-box-1').getByTestId('row-gpu')).toContainText('58%')
    await expect(row(page, 'gpu-box-1').getByTestId('row-power')).toHaveText(new RegExp(`${DASH}$`))
    await expect(row(page, 'edge-cpu').getByTestId('row-tps')).toHaveText(new RegExp(`${DASH}$`))
    await expect(row(page, 'edge-cpu').getByTestId('row-power')).toContainText('41 W')
    await row(page, 'gpu-box-1').locator('.wk-row__main').click()
    const insp = page.getByTestId('node-inspector')
    await expect(insp.getByTestId('insp-power')).toContainText(DASH)
    await expect(insp.getByTestId('insp-power')).toContainText('Not reported')
    await expect(insp.getByTestId('insp-gpu')).toContainText('58%')
    await expect(insp.getByTestId('insp-gpu')).toContainText('Not reported')
  })

  test('the worker page shows a dash for the missing readings and derives nothing from them', async ({ page }) => {
    await openDetail(page, 'partial')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('96.5')
    await expect(page.getByTestId('tile-power-value')).toHaveText(DASH)
    await expect(page.getByTestId('tile-power')).toContainText(`${DASH} W per tok/s`)
    await expect(page.getByTestId('tile-power')).toContainText(`${DASH} Wh per 1k tokens`)
    await expect(page.getByTestId('tile-throughput')).toContainText(`Prompt ${DASH} tok/s`)
    await expect(page.getByTestId('tile-gpu-temp')).toContainText(DASH)
  })
})

test.describe('Workers: the worker page', () => {
  test('shows the tiles, the derived energy labelled as derived, and a rate for each model', async ({ page }) => {
    await openDetail(page, 'full')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
    await expect(page.getByTestId('tile-throughput')).toContainText('Prompt 1,980 tok/s')
    await expect(page.getByTestId('tile-throughput')).toContainText('first token p50 0.31 s')
    await expect(page.getByTestId('tile-power-value')).toHaveText('338')
    await expect(page.getByTestId('tile-power')).toContainText("Worker's own reading")
    await expect(page.getByTestId('tile-power')).toContainText('2.4 W per tok/s')
    await expect(page.getByTestId('tile-power')).toContainText('0.66 Wh per 1k tokens, derived')
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('94')
    await expect(page.getByTestId('tile-gpu-temp')).toContainText('71 °C')
    await expect(page.getByTestId('tile-vram')).toContainText('60')
    await expect(page.getByRole('region', { name: 'Node resources' })).toContainText('RAM')
    await expect(page.getByRole('columnheader', { name: 'tok/s' })).toBeVisible()
    const cells = page.getByTestId('model-tps')
    await expect(cells.nth(0)).toHaveText('98.2')
    await expect(cells.nth(1)).toHaveText(DASH)
  })

  test('no watts per token is worked out below the rate floor', async ({ page }) => {
    const nodes = telemetryNodes('full').map(n => (n.id === 'n-gpu1' ? { ...n, telemetry: { ...n.telemetry, tokens_per_second: 0.2 } } : n))
    await openDetail(page, 'full', { nodes })
    await expect(page.getByTestId('tile-power')).toContainText(`${DASH} W per tok/s`)
    await expect(page.getByTestId('tile-power')).toContainText(`${DASH} Wh per 1k tokens`)
  })

  test('a tile that a worker lacks still shows when another worker reports it', async ({ page }) => {
    // gpu-box-3 reports nothing, but gpu-box-1 reports everything.
    await openDetail(page, 'full', { id: 'n-gpu3' })
    await expect(page.getByTestId('tile-throughput-value')).toHaveText(DASH)
    await expect(page.getByTestId('tile-power-value')).toHaveText(DASH)
    await expect(page.getByTestId('tile-gpu-value')).toHaveText(DASH)
  })
})

test.describe('Workers: thresholds', () => {
  test('a hot GPU and a nearly full VRAM carry a word as well as a colour', async ({ page }) => {
    const nodes = telemetryNodes('hot').map(n => (n.id === 'n-gpu1' ? { ...n, available_vram: 2 * GB } : n))
    await openDetail(page, 'hot', { nodes })
    await expect(page.getByTestId('tile-gpu')).toContainText('Hot')
    await expect(page.getByTestId('tile-gpu-value').locator('..')).toHaveAttribute('data-level', 'error')
    await expect(page.getByTestId('tile-vram')).toContainText('Nearly full')
    await expect(page.getByTestId('tile-vram-value').locator('..')).toHaveAttribute('data-level', 'error')
  })

  test('a normal reading has no word and no colour', async ({ page }) => {
    await openDetail(page, 'full')
    await expect(page.getByTestId('tile-gpu')).not.toContainText('Hot')
    await expect(page.getByTestId('tile-vram')).not.toContainText('Nearly full')
    await expect(page.getByTestId('tile-gpu-value').locator('..')).not.toHaveAttribute('data-level', 'error')
    await expect(page.getByTestId('tile-vram-value').locator('..')).not.toHaveAttribute('data-level', 'error')
  })

  test('the inspector names the threshold too', async ({ page }) => {
    const nodes = telemetryNodes('hot').map(n => (n.id === 'n-gpu1' ? { ...n, available_vram: 2 * GB } : n))
    await mockSwarm(page, { nodes, replicas: telemetryReplicas('hot'), history: telemetryHistory('hot') })
    await page.goto('/app/nodes')
    await row(page, 'gpu-box-1').locator('.wk-row__main').click()
    const insp = page.getByTestId('node-inspector')
    await expect(insp.getByTestId('insp-gpu')).toContainText('87 °C · Hot')
    await expect(insp.getByTestId('insp-memory')).toContainText('Nearly full')
  })
})

test.describe('Workers: labels', () => {
  test('power is named as GPU power and the measuring windows are shown', async ({ page }) => {
    await openDetail(page, 'full')
    await expect(page.getByTestId('tile-power').locator('.wk-hero__label')).toHaveText('GPU power')
    await expect(page.getByTestId('tile-throughput')).toContainText('Rates: last 10 s · first token: last 5 min')
  })

  test('the list names GPU power and the window of the rate', async ({ page }) => {
    await openList(page, 'full')
    await expect(page.locator('.wk-head__power')).toHaveText('GPU power')
    await row(page, 'gpu-box-1').locator('.wk-row__main').click()
    const insp = page.getByTestId('node-inspector')
    await expect(insp.getByTestId('insp-power')).toContainText('GPU power')
    await expect(insp.getByTestId('insp-throughput')).toContainText('generated, last 10 s')
  })

  test('each graph has a text alternative that names its own series', async ({ page }) => {
    await openDetail(page, 'full')
    const alt = id => page.getByTestId(id).getByTestId('sparkline')
    await expect(alt('tile-throughput')).toContainText(/Last hour of generated tokens per second, from .+ to .+/)
    await expect(alt('tile-power')).toContainText(/Last hour of GPU power in watts, from .+ to .+/)
    await expect(alt('tile-gpu')).toContainText(/Last hour of GPU use in percent, from .+ to .+/)
  })
})

test.describe('Workers: the graph', () => {
  test('a null point breaks the line and a history with fewer than two points draws nothing', async ({ page }) => {
    // The partial history has a gap in the middle of the hour.
    await openDetail(page, 'partial')
    await expect(page.getByTestId('tile-throughput').locator('.spark__line')).toHaveCount(2)
    await expect(page.getByTestId('tile-throughput').locator('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  test('an idle hour is one flat line, and time nobody observed stays empty', async ({ page }) => {
    // Idle for 5 minutes, unobserved for 20, then idle again for 5.
    const now = Date.now()
    const idle = (from, count) => Array.from({ length: count }, (_, i) => ({ ts: new Date(now - (from - i) * 30_000).toISOString(), tokens_per_second: 0, power_watts: null, gpu_utilization_percent: null, vram_used_percent: null }))
    await openDetail(page, 'full', { history: { 'n-gpu1': { interval_seconds: 30, points: [...idle(60, 10), ...idle(10, 10)] } } })
    const lines = page.getByTestId('tile-throughput').locator('.spark__line')
    await expect(lines).toHaveCount(2)
    // The two runs sit at their times: half the hour ago and now.
    const starts = await lines.evaluateAll(paths => paths.map(path => Number(path.getAttribute('d').slice(1).split(' ')[0])))
    expect(starts[0]).toBeGreaterThan(40)
    expect(starts[0]).toBeLessThan(60)
    expect(starts[1]).toBeGreaterThan(85)
  })

  test('without a history the tile is drawn with no graph', async ({ page }) => {
    await openDetail(page, 'full', { history: {} })
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
    await expect(page.getByTestId('sparkline')).toHaveCount(0)
  })

  test('a history of one point draws nothing', async ({ page }) => {
    await openDetail(page, 'full', { history: { 'n-gpu1': historyAnswer(100, { count: 1 }) } })
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
    await expect(page.getByTestId('sparkline')).toHaveCount(0)
  })
})

test.describe('Workers: history polling', () => {
  test('reads the history while the page is open and stops while the tab is hidden', async ({ page }) => {
    await page.clock.install()
    const polls = await openDetail(page, 'full')
    await expect.poll(() => polls.length).toBeGreaterThan(0)
    const hide = hidden => page.evaluate(value => {
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => value })
      document.dispatchEvent(new Event('visibilitychange'))
    }, hidden)
    await hide(true)
    const before = polls.length
    await page.clock.fastForward(60_000)
    await page.waitForTimeout(300)
    expect(polls.length).toBe(before)
    // Back in view: it reads at once and goes on.
    await hide(false)
    await expect.poll(() => polls.length).toBeGreaterThan(before)
  })

  test('the overview reads no history for a worker that reports no rate', async ({ page }) => {
    const polls = await openList(page, 'full')
    await expect.poll(() => polls.length).toBeGreaterThan(0)
    // gpu-box-1 and edge-cpu report a rate; the down worker and the rest do not.
    expect([...new Set(polls)].sort()).toEqual(['n-edge', 'n-gpu1'])
  })
})

test.describe('Workers: on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the strip is a block of four, each worker is a card with labelled readings, and nothing scrolls sideways', async ({ page }) => {
    await openList(page, 'full')
    const items = page.locator('dl[aria-label="Fleet summary"] > div')
    await expect(items).toHaveCount(4)
    await expect(items.nth(0)).toContainText('Throughput')
    await expect(items.nth(1)).toContainText('GPU power draw')
    const card = row(page, 'gpu-box-1')
    await expect(card.getByTestId('row-tps')).toBeVisible()
    await expect(card.getByTestId('row-tps').locator('.wk-row__lab')).toBeVisible()
    await expect(card.getByTestId('row-gpu').locator('.wk-row__lab')).toBeVisible()
    await expect(card.getByTestId('row-power').locator('.wk-row__lab')).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })

  test('the worker page puts the rate and the VRAM on their own rows and power beside GPU', async ({ page }) => {
    await openDetail(page, 'full')
    const box = id => page.getByTestId(id).boundingBox()
    const [rate, power, gpu, vram] = await Promise.all(['tile-throughput', 'tile-power', 'tile-gpu', 'tile-vram'].map(box))
    expect(rate.width).toBeGreaterThan(power.width * 1.8)
    expect(power.y).toBeGreaterThan(rate.y)
    // Power and GPU share a row; the VRAM tile has a row of its own.
    expect(Math.abs(power.y - gpu.y)).toBeLessThan(5)
    expect(vram.y).toBeGreaterThan(gpu.y)
    expect(vram.width).toBeGreaterThan(gpu.width * 1.8)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })
})

// This machine: a single install reports the same readings, in the same tiles.
const RESOURCES = {
  type: 'gpu', available: true, gpus: [{ total_vram: 24 * GB, used_vram: 12 * GB, free_vram: 12 * GB }],
  ram: { total: 64 * GB, used: 32 * GB, free: 8 * GB, available: 32 * GB }, cpu: { logical_cores: 16, usage_percent: 50, load_1: 7.5 },
  disk: { total: 1000 * GB, used: 400 * GB, available: 600 * GB }, aggregate: {},
}
const loaded = rate => [
  { id: 'qwen3-8b-instruct', backend: 'llama-cpp', ...(rate ? { tokens_per_second: rate } : {}), process: { pid: 4001, rss_bytes: 9 * GB, memory_percent: 14, cpu_percent: 22, started_at: new Date(Date.now() - 3600e3).toISOString() } },
  { id: 'whisper-large-v3', backend: 'whisper', process: { pid: 4002, rss_bytes: 2 * GB, memory_percent: 3, cpu_percent: 1, started_at: new Date(Date.now() - 3600e3).toISOString() } },
]
async function openMachine(page, kind) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], user: { id: 'admin', name: 'Admin', role: 'admin', provider: 'local' } } }))
  await mockOperate(page, {
    resources: RESOURCES, loaded: loaded(kind === 'none' ? null : 64.3), telemetry: localTelemetry(kind), localHistory: kind === 'none' ? null : historyAnswer(64),
  })
  await page.goto('/app/nodes')
  await expect(page.getByTestId('local-machine')).toBeVisible({ timeout: 15_000 })
}

test.describe('This machine: telemetry', () => {
  test('full: the same tiles as a worker, the graph and a rate for each model', async ({ page }) => {
    await openMachine(page, 'full')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('64.3')
    await expect(page.getByTestId('tile-throughput')).toContainText('Prompt 880 tok/s')
    await expect(page.getByTestId('tile-power-value')).toHaveText('182')
    await expect(page.getByTestId('tile-power')).toContainText("This machine's own reading")
    await expect(page.getByTestId('tile-power')).toContainText('2.8 W per tok/s')
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('71')
    await expect(page.getByTestId('tile-gpu-temp')).toContainText('66 °C')
    await expect(page.getByTestId('tile-vram')).toContainText('50')
    await expect(page.getByTestId('tile-throughput').getByTestId('sparkline')).toHaveCount(1)
    const cells = page.getByTestId('local-model-tps')
    await expect(cells.nth(0)).toHaveText('64.3')
    await expect(cells.nth(1)).toHaveText(DASH)
  })

  test('none: only the VRAM tile, no rate column, and no history read', async ({ page }) => {
    let reads = 0
    await page.route('**/api/resources/history*', route => { reads += 1; return route.fulfill({ status: 404, json: {} }) })
    await openMachine(page, 'none')
    await expect(page.getByTestId('tile-vram')).toBeVisible()
    for (const id of ['tile-throughput', 'tile-power', 'tile-gpu']) await expect(page.getByTestId(id)).toHaveCount(0)
    await expect(page.getByTestId('local-model-tps')).toHaveCount(0)
    expect(reads).toBe(0)
  })

  test('partial: the reported tiles show, the others are left out, nothing is guessed', async ({ page }) => {
    await openMachine(page, 'partial')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('41')
    await expect(page.getByTestId('tile-throughput')).toContainText(`Prompt ${DASH} tok/s`)
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('38')
    await expect(page.getByTestId('tile-gpu-temp')).toContainText(DASH)
    await expect(page.getByTestId('tile-power')).toHaveCount(0)
  })
})
