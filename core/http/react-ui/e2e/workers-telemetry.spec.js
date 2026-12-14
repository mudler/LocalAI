import { test, expect } from './coverage-fixtures.js'
import { mockSwarm, GB } from './swarm-fixtures.js'
import { mockOperate } from './operate-fixtures.js'
import { historyAnswer, localTelemetry, telemetryHistory, telemetryNodes, telemetryReplicas } from './telemetry-fixtures.js'

// The optional readings a worker reports: tokens per second, GPU use, power
// and temperature. Every one may be absent. Nothing is hidden for that: a value
// that is not reported shows an en dash (never zero), a rate that is not being
// generated is the last measured one with its age, the layout is the same in
// every state, and colour appears only with a threshold word. Every call is
// stubbed.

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

const strip = page => page.locator('dl[aria-label="Fleet summary"]')
const dash = new RegExp(DASH)

test.describe('Workers list: telemetry present', () => {
  test('the strip totals the rate and the GPU power of the workers that report them', async ({ page }) => {
    await openList(page, 'full')
    await expect(strip(page)).toContainText('Throughput')
    await expect(page.getByTestId('strip-tps')).toHaveText('161')
    await expect(strip(page)).toContainText('GPU power')
    await expect(page.getByTestId('strip-power')).toHaveText('338')
    await expect(strip(page)).toContainText('from 1 of 4 machines')
    const graph = strip(page).getByTestId('mini-bars')
    await expect(graph).toHaveCount(1)
    await expect(graph.locator('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  test('the totals of the fleet summary win over the sums of the page', async ({ page }) => {
    await openList(page, 'full', { summary: { total_tokens_per_second: 500, total_power_watts: 900, power_reporting_nodes: 3, nodes: 4 } })
    await expect(page.getByTestId('strip-tps')).toHaveText('500')
    await expect(page.getByTestId('strip-power')).toHaveText('900')
    await expect(strip(page)).toContainText('from 3 of 4 machines')
  })

  test('a row shows its rate with a graph, its GPU and its power; a value a worker does not report is a dash', async ({ page }) => {
    await openList(page, 'full')
    const full = row(page, 'gpu-box-1')
    await expect(full.getByTestId('row-tps')).toContainText('142tok/s')
    await expect(full.getByTestId('row-tps')).toContainText('Completed requests')
    await expect(full.getByTestId('row-tps').locator('rect').first()).toBeAttached()
    await expect(full.getByTestId('row-gpu')).toContainText('94%')
    await expect(full.getByTestId('row-gpu')).toContainText('71 °C')
    await expect(full.getByTestId('row-power')).toContainText('338W')
    const rateOnly = row(page, 'edge-cpu')
    await expect(rateOnly.getByTestId('row-tps')).toContainText('18.2')
    await expect(rateOnly.getByTestId('row-gpu')).toContainText(dash)
    await expect(rateOnly.getByTestId('row-power')).toContainText(dash)
    for (const name of ['agent-host', 'gpu-box-3']) {
      for (const cell of ['row-tps', 'row-gpu', 'row-power']) await expect(row(page, name).getByTestId(cell)).toContainText(dash)
    }
  })

  test('a worker that stopped generating shows the last rate, dimmed, with its age', async ({ page }) => {
    const nodes = telemetryNodes('full').map(n => (n.id === 'n-gpu1' ? { ...n, telemetry: { power_watts: 60, sampled_at: new Date().toISOString() } } : n))
    await openList(page, 'full', { nodes })
    const figure = row(page, 'gpu-box-1').getByTestId('row-tps').locator('.wk-fig')
    await expect(figure).toHaveAttribute('data-state', 'idle')
    await expect(figure).toHaveAttribute('data-dim', 'true')
    await expect(figure).toContainText('ago')
    await expect(figure).not.toContainText(DASH)
  })

  test('the whole row is a link to the page of the worker, and the checkbox stays usable', async ({ page }) => {
    await openList(page, 'full')
    const first = row(page, 'gpu-box-1')
    await first.getByRole('checkbox').check()
    await expect(page).toHaveURL(/\/app\/nodes$/)
    await expect(page.getByText('1 selected')).toBeVisible()
    await first.getByTestId('row-power').click({ force: true })
    await expect(page).toHaveURL(/\/app\/nodes\/n-gpu1$/)
    await expect(page.getByTestId('node-detail')).toBeVisible()
  })

  test('the row link opens with the keyboard', async ({ page }) => {
    await openList(page, 'full')
    await row(page, 'edge-cpu').getByRole('link', { name: 'edge-cpu' }).focus()
    await page.keyboard.press('Enter')
    await expect(page).toHaveURL(/\/app\/nodes\/n-edge$/)
  })

  test('the history of the list is one request, whatever the number of workers', async ({ page }) => {
    const polls = await openList(page, 'full')
    await expect.poll(() => polls.length).toBeGreaterThan(0)
    expect([...new Set(polls)]).toEqual(['*'])
  })
})

test.describe('Workers: a worker that stopped answering', () => {
  test('dates every reading by its last report, on the list and on its page', async ({ page }) => {
    const nodes = telemetryNodes('full')
    const seen = Date.parse(nodes.find(n => n.id === 'n-gpu2').last_heartbeat)
    // The point that holds the last heartbeat is stamped with the end of its
    // interval, up to 30 s after it.
    await mockSwarm(page, { nodes, history: { 'n-gpu2': historyAnswer(60, { end: seen + 29_000 }) } })
    await page.goto('/app/nodes')
    const down = row(page, 'gpu-box-2')
    await expect(down.getByTestId('row-status')).toContainText('seen 4 min ago', { timeout: 15_000 })
    for (const cell of ['row-tps', 'row-gpu', 'row-memory', 'row-power']) await expect(down.getByTestId(cell)).toContainText('4 min ago')
    await expect(down).not.toContainText('<1 min')

    await page.goto('/app/nodes/n-gpu2')
    for (const id of ['throughput', 'gpu', 'vram', 'power']) await expect(page.getByTestId(`tile-${id}-sub`)).toContainText('4 min ago', { timeout: 15_000 })
  })
})

test.describe('Workers: nothing is hidden when data is missing', () => {
  test('the list keeps its tiles and columns and says dash', async ({ page }) => {
    await openList(page, 'none')
    await expect(strip(page).locator(':scope > div')).toHaveCount(6)
    await expect(page.getByTestId('strip-tps')).toHaveText(DASH)
    await expect(page.getByTestId('strip-power')).toHaveText(DASH)
    for (const name of ['Worker', 'Status', 'Models', 'Throughput · 1 h', 'GPU', 'Memory', 'GPU power']) {
      await expect(page.getByRole('columnheader', { name, exact: true })).toBeVisible()
    }
    const card = row(page, 'gpu-box-1')
    for (const cell of ['row-tps', 'row-gpu', 'row-power']) await expect(card.getByTestId(cell)).toContainText(dash)
    await expect(card.getByTestId('mini-bars')).toBeVisible()
  })

  test('the worker page keeps its four charts and every figure', async ({ page }) => {
    await openDetail(page, 'none', { history: {} })
    for (const id of ['throughput', 'power', 'gpu']) {
      await expect(page.getByTestId(`tile-${id}-value`)).toHaveText(DASH)
      await expect(page.getByTestId(`tile-${id}-sub`)).toHaveText('not reported')
    }
    await expect(page.getByTestId('tile-vram-value')).toHaveText('60')
    for (const id of ['ttft', 'prompt', 'energy', 'flight', 'cpu', 'ram', 'disk']) await expect(page.getByTestId(`figure-${id}`)).toBeVisible()
    await expect(page.getByTestId('figure-ttft')).toContainText(DASH)
  })
})

test.describe('Workers: the layout does not depend on the data', () => {
  const idleNodes = () => telemetryNodes('full').map(n => (n.telemetry ? { ...n, telemetry: { sampled_at: new Date().toISOString() } } : n))
  const boxes = (page, selector) => page.locator(selector).evaluateAll(list => list.map(el => {
    const r = el.getBoundingClientRect()
    return [Math.round(r.x), Math.round(r.y), Math.round(r.width), Math.round(r.height)]
  }))

  for (const width of [1440, 1280, 390]) {
    test(`the list has the same boxes generating, idle and without data at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 })
      const selector = '[data-row] > span, dl[aria-label="Fleet summary"] > div'
      await openList(page, 'full')
      await expect(page.getByTestId('strip-tps')).toHaveText('161')
      const generating = await boxes(page, selector)
      for (const extra of [{ nodes: idleNodes() }, { nodes: telemetryNodes('none'), history: {} }]) {
        await page.unrouteAll({ behavior: 'ignoreErrors' })
        await openList(page, 'full', extra)
        await expect(page.getByTestId('strip-tps')).not.toHaveText('161')
        expect(await boxes(page, selector)).toEqual(generating)
      }
      // No header cell spills over the next one or out of the table.
      expect(await page.evaluate(() => {
        const cells = [...document.querySelectorAll('.wk-list__head > span')].filter(el => el.offsetParent)
        return cells.every(el => el.scrollWidth <= el.clientWidth + 1) && document.documentElement.scrollWidth <= document.documentElement.clientWidth
      })).toBe(true)
    })

    test(`the worker page has the same boxes generating and idle at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 })
      const selector = '.wk-chart, .wk-figures > span, .wk-mtable tbody tr'
      await openDetail(page, 'full')
      await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
      await expect(page.locator('.wk-mtable tbody tr')).toHaveCount(2)
      const generating = await boxes(page, selector)
      await page.unrouteAll({ behavior: 'ignoreErrors' })
      await openDetail(page, 'full', { nodes: idleNodes() })
      await expect(page.getByTestId('tile-throughput-value')).not.toHaveText('142')
      await expect(page.locator('.wk-mtable tbody tr')).toHaveCount(2)
      expect(await boxes(page, selector)).toEqual(generating)
    })
  }
})

test.describe('Workers: the worker page', () => {
  test('shows the four charts, the figures and the rate of each model', async ({ page }) => {
    await openDetail(page, 'full')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
    await expect(page.getByTestId('tile-throughput-sub')).toHaveText('Completed requests')
    await expect(page.getByTestId('tile-power-value')).toHaveText('338')
    await expect(page.getByTestId('tile-power-sub')).toHaveText("Worker's own reading")
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('94')
    await expect(page.getByTestId('tile-gpu-sub')).toHaveText('71 °C')
    await expect(page.getByTestId('tile-vram-value')).toHaveText('60')
    await expect(page.getByTestId('figure-prompt')).toContainText('1,980tok/s')
    await expect(page.getByTestId('figure-ttft')).toContainText('0.31s')
    await expect(page.getByTestId('figure-ttft')).toContainText('p95 0.82 s')
    await expect(page.getByTestId('figure-energy')).toContainText('0.66Wh')
    await expect(page.getByTestId('figure-energy')).toContainText('2.4 W per tok/s')
    await expect(page.getByRole('region', { name: 'Node resources' })).toContainText('RAM')
    const cells = page.getByTestId('model-tps')
    await expect(cells.nth(0)).toContainText('98.2tok/s')
    // A request in flight has no rate until it ends.
    await expect(cells.nth(1)).toContainText('working')
  })

  test('no energy per token is worked out below the rate floor', async ({ page }) => {
    const nodes = telemetryNodes('full').map(n => (n.id === 'n-gpu1' ? { ...n, telemetry: { ...n.telemetry, tokens_per_second: 0.2 } } : n))
    await openDetail(page, 'full', { nodes })
    await expect(page.getByTestId('figure-energy')).toContainText('idle')
    await expect(page.getByTestId('figure-energy')).not.toContainText('Wh per')
  })

  test('idle says idle, and a backend without timings says dash', async ({ page }) => {
    const nodes = telemetryNodes('full').map(n => (n.id === 'n-gpu1' ? { ...n, telemetry: { power_watts: 60, sampled_at: new Date().toISOString() } } : n))
    await openDetail(page, 'full', { nodes })
    await expect(page.getByTestId('tile-throughput-sub')).toContainText('ago')
    await expect(page.getByTestId('figure-ttft')).toContainText('idle')
    await expect(page.getByTestId('figure-ttft')).toContainText('none in 5 min')

    const untimed = { interval_seconds: 30, points: [{ ts: new Date().toISOString(), tokens_per_second: null, untimed: true }] }
    await page.unrouteAll({ behavior: 'ignoreErrors' })
    await openDetail(page, 'full', { nodes, history: { 'n-gpu1': untimed } })
    await expect(page.getByTestId('tile-throughput-value')).toHaveText(DASH)
    await expect(page.getByTestId('figure-ttft')).toContainText(DASH)
  })

  test('a failed poll keeps what the page had', async ({ page }) => {
    await page.clock.install()
    await openDetail(page, 'full')
    await expect(page.getByTestId('model-tps')).toHaveCount(2)
    await expect(page.locator('.wk-chart__bar').first()).toBeAttached()
    await page.route('**/api/nodes/n-gpu1**', route => route.fulfill({ status: 500, json: { error: 'down' } }))
    await page.clock.fastForward(25_000)
    await page.waitForTimeout(300)
    await expect(page.getByTestId('model-tps')).toHaveCount(2)
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('142')
    await expect(page.locator('.wk-chart__bar').first()).toBeAttached()
  })

  test('the charts share one cursor, with the pointer and with the arrow keys', async ({ page }) => {
    await openDetail(page, 'full')
    const plot = page.getByTestId('tile-throughput').locator('.wk-chart__plot')
    await expect(page.locator('.wk-chart__bar').first()).toBeAttached()
    const box = await plot.boundingBox()
    await page.mouse.move(box.x + box.width * 0.9, box.y + box.height / 2)
    await expect(page.locator('.wk-chart__cursor')).toHaveCount(4)
    await expect(page.getByTestId('tile-power-sub')).toHaveText(/\d{1,2}[:.]\d{2}/)
    await page.mouse.move(0, 0)
    await expect(page.locator('.wk-chart__cursor')).toHaveCount(0)
    await plot.focus()
    await page.keyboard.press('ArrowLeft')
    await expect(page.locator('.wk-chart__cursor')).toHaveCount(4)
    await page.keyboard.press('Escape')
    await expect(page.locator('.wk-chart__cursor')).toHaveCount(0)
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
})

test.describe('Workers: the graphs', () => {
  test('each chart has a text alternative that names its own series', async ({ page }) => {
    await openDetail(page, 'full')
    const alt = id => page.getByTestId(id).locator('.wk-chart__plot')
    await expect(alt('tile-throughput')).toHaveAttribute('aria-label', /Output while generating, last hour, from .+ to .+/)
    await expect(alt('tile-power')).toHaveAttribute('aria-label', /GPU power, last hour, from .+ to .+/)
    await expect(alt('tile-gpu')).toHaveAttribute('aria-label', /GPU, last hour, from .+ to .+/)
    await expect(page.getByTestId('tile-throughput').locator('svg')).toHaveAttribute('aria-hidden', 'true')
  })

  test('time nobody observed stays empty and runs sit at their times', async ({ page }) => {
    // Idle for 5 minutes, unobserved for 20, then idle again for 5.
    const now = Date.now()
    const idle = (from, count) => Array.from({ length: count }, (_, i) => ({ ts: new Date(now - (from - i) * 30_000).toISOString(), tokens_per_second: 0 }))
    await openDetail(page, 'full', { history: { 'n-gpu1': { interval_seconds: 30, points: [...idle(60, 10), ...idle(10, 10)] } } })
    const lines = page.getByTestId('tile-throughput').locator('.wk-chart__base')
    await expect(lines).toHaveCount(2)
    const starts = await lines.evaluateAll(paths => paths.map(path => Number(path.getAttribute('d').slice(1).split(' ')[0])))
    expect(starts[0]).toBeGreaterThan(400)
    expect(starts[0]).toBeLessThan(600)
    expect(starts[1]).toBeGreaterThan(780)
  })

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
    await hide(false)
    await expect.poll(() => polls.length).toBeGreaterThan(before)
  })
})

test.describe('Workers: on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the strip is a block of four, each worker is a card with labelled readings, and nothing scrolls sideways', async ({ page }) => {
    await openList(page, 'full')
    const items = strip(page).locator(':scope > div')
    await expect(items).toHaveCount(4)
    await expect(items.nth(0)).toContainText('Throughput')
    await expect(items.nth(1)).toContainText('GPU power')
    const card = row(page, 'gpu-box-1')
    for (const cell of ['row-tps', 'row-gpu', 'row-power', 'row-memory']) await expect(card.getByTestId(cell).locator('.wk-fig__label')).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })

  test('the worker page stacks the charts and nothing scrolls sideways', async ({ page }) => {
    await openDetail(page, 'full')
    const [rate, gpu, vram, power] = await Promise.all(['throughput', 'gpu', 'vram', 'power'].map(id => page.getByTestId(`tile-${id}`).boundingBox()))
    expect(gpu.y).toBeGreaterThan(rate.y)
    expect(vram.y).toBeGreaterThan(gpu.y)
    expect(power.y).toBeGreaterThan(vram.y)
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
async function openMachine(page, kind, extra = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], user: { id: 'admin', name: 'Admin', role: 'admin', provider: 'local' } } }))
  await mockOperate(page, {
    resources: RESOURCES, loaded: loaded(kind === 'none' ? null : 64.3), telemetry: localTelemetry(kind), localHistory: kind === 'none' ? null : historyAnswer(64, { watts: kind === 'full' }), ...extra,
  })
  await page.goto('/app/nodes')
  await expect(page.getByTestId('local-machine')).toBeVisible({ timeout: 15_000 })
}

test.describe('This machine: telemetry', () => {
  test('full: the same charts as a worker, the figures and a rate for each model', async ({ page }) => {
    await openMachine(page, 'full')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('64.3')
    await expect(page.getByTestId('figure-prompt')).toContainText('880')
    await expect(page.getByTestId('tile-power-value')).toHaveText('182')
    await expect(page.getByTestId('tile-power-sub')).toHaveText("This machine's own reading")
    await expect(page.getByTestId('figure-energy')).toContainText('2.8 W per tok/s')
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('71')
    await expect(page.getByTestId('tile-gpu-sub')).toHaveText('66 °C')
    await expect(page.getByTestId('tile-vram-value')).toHaveText('50')
    await expect(page.locator('.wk-chart__bar').first()).toBeAttached()
    const cells = page.getByTestId('local-model-tps')
    await expect(cells.nth(0)).toHaveText('64.3')
    await expect(cells.nth(1)).toHaveText('idle')
  })

  test('none: every chart stays and says what is not reported', async ({ page }) => {
    await openMachine(page, 'none')
    for (const id of ['throughput', 'power', 'gpu']) await expect(page.getByTestId(`tile-${id}-value`)).toHaveText(DASH)
    await expect(page.getByTestId('tile-vram-value')).toHaveText('50')
    await expect(page.getByTestId('local-model-tps')).toHaveCount(2)
  })

  test('partial: the reported readings show and nothing is guessed', async ({ page }) => {
    await openMachine(page, 'partial')
    await expect(page.getByTestId('tile-throughput-value')).toHaveText('41')
    await expect(page.getByTestId('tile-gpu-value')).toHaveText('38')
    await expect(page.getByTestId('figure-ttft')).toContainText('idle')
    await expect(page.getByTestId('tile-power-value')).toHaveText(DASH)
  })
})

test.describe('Live output', () => {
  const end = Math.floor(Date.now() / 1000) * 1000
  const point = (seconds = 0, extra = {}) => ({
    as_of: new Date(end - seconds * 1000).toISOString(), window_seconds: 10, coverage: 'complete',
    output_tps: 80, per_stream_tps: 20, generating: 4, in_flight: 5, ...extra,
  })
  const nodes = live => telemetryNodes().map(node => node.id === 'n-gpu1' ? { ...node, telemetry: { ...node.telemetry, live } } : node)
  const history = { ...historyAnswer(142), live: [point(4), point(2), point(1, { generating: 3 }), point()] }

  test.beforeEach(async ({ page }) => { await page.clock.install({ time: new Date(end) }) })

  test('the fleet labels partial totals and excludes completed requests', async ({ page }) => {
    await openList(page, 'full', { nodes: nodes(point()), summary: { total_tokens_per_second: 500 } })
    await expect(page.getByTestId('strip-tps')).toHaveText('80')
    await expect(strip(page)).toContainText('Partial · 1/4')
    await expect(row(page, 'gpu-box-1').getByTestId('row-tps')).toContainText('80tok/s')
    await expect(row(page, 'edge-cpu').getByTestId('row-tps')).toContainText('Completed requests')
  })

  test('the live minute stays separate from history and expires after two missed polls', async ({ page }) => {
    const replicas = telemetryReplicas().map(r => ({ ...r, live: point(0, { output_tps: 40 }) }))
    await mockSwarm(page, { nodes: nodes(point()), replicas, history: { 'n-gpu1': history } })
    await page.goto('/app/nodes/n-gpu1')
    const panel = page.getByTestId('live-throughput')
    await expect(panel).toBeVisible({ timeout: 15_000 })
    await expect(panel).toContainText('80tok/s')
    await expect(panel).toContainText('20tok/s')
    await expect(panel).toContainText('1,980tok/s')
    await expect(page.getByTestId('model-tps').first()).toContainText('40tok/s')
    await expect(page.getByTestId('tile-throughput')).toContainText('Output while generating')
    await page.getByTestId('window-24h').click()
    await expect(panel).toContainText('80tok/s')
    const plot = panel.getByRole('slider')
    await expect(plot.locator('path[data-series="output"]')).toHaveCount(2)
    await plot.focus()
    await plot.press('ArrowLeft')
    await expect(plot).toHaveAttribute('aria-valuetext', /20 tok\/s.*3/)
    await plot.press('Escape')
    await page.route('**/api/nodes/n-gpu1**', route => route.fulfill({ status: 500, json: {} }))
    await page.clock.fastForward(11_000)
    await expect(panel).toContainText('Live rate unavailable')
    await expect(panel).not.toContainText('80tok/s')
    await expect(page.getByTestId('model-tps').first()).not.toContainText('40tok/s')
  })

  test('waiting for output is distinct from idle or unavailable', async ({ page }) => {
    await openDetail(page, 'full', { nodes: nodes(point(0, { generating: 0, output_tps: 0, per_stream_tps: null })) })
    await expect(page.getByTestId('live-throughput')).toContainText('Waiting for output')
    await expect(page.getByTestId('live-throughput')).toContainText('0tok/s')
  })

  test('a worker running other inference keeps its request count and never says idle', async ({ page }) => {
    const sample = point(0, { in_flight: 0, generating: 0, output_tps: 0, per_stream_tps: null })
    await openDetail(page, 'full', { nodes: nodes(sample) })
    await expect(page.getByTestId('figure-flight')).toContainText('3')
    await expect(page.getByTestId('live-throughput').locator('.wk-live__head')).not.toContainText('idle')
  })

  test('a local model still working prevents an idle status between polls', async ({ page }) => {
    await openMachine(page, 'full', {
      loaded: [{ ...loaded(50)[0], live: point() }],
      telemetry: { ...localTelemetry(), live: point(1, { in_flight: 0, generating: 0, output_tps: 0, per_stream_tps: null }) },
    })
    await expect(page.getByTestId('local-model-tps')).toHaveText('80')
    await expect(page.getByTestId('live-throughput').locator('.wk-live__head')).not.toContainText('idle')
  })

  test('an idle sample keeps recent output until the window expires', async ({ page }) => {
    const sample = point(0, { in_flight: 0, generating: 0, output_tps: 10 })
    await mockSwarm(page, { nodes: nodes(sample).map(n => ({ ...n, in_flight_count: 0 })), replicas: [] })
    await page.goto('/app/nodes/n-gpu1')
    const panel = page.getByTestId('live-throughput')
    await expect(panel.locator('.wk-live__head')).toContainText('idle')
    await expect(panel).toContainText('10tok/s')
    Object.assign(sample, point(-5, { in_flight: 0, generating: 0, output_tps: 0, per_stream_tps: null }))
    await page.clock.fastForward(5000)
    await expect(panel.locator('[data-metric="output"]')).toContainText('0tok/s')
    await expect(panel.locator('[data-metric="perStream"]')).toContainText(DASH)
  })

  test('incomplete coverage keeps observable counts and never falls back to history', async ({ page }) => {
    await openDetail(page, 'full', { nodes: nodes(point(0, { coverage: 'unavailable' })) })
    const panel = page.getByTestId('live-throughput')
    await expect(panel).toContainText('Live rate unavailable')
    await expect(panel.locator('[data-metric="output"]')).toContainText(DASH)
    await expect(panel.locator('[data-metric="generating"]')).toContainText('4')
    await expect(page.getByTestId('tile-throughput')).toContainText('142')
    await panel.locator('summary').press('Enter')
    await expect(panel.getByText(/Gaps mean missing data/)).toBeVisible()
  })

  test('local models and the phone layout show live output even before completion', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await openMachine(page, 'full', {
      loaded: [{ ...loaded(50)[0], live: point() }],
      telemetry: { ...localTelemetry(), live: point() }, localHistory: history,
    })
    await expect(page.getByTestId('live-throughput')).toContainText('80tok/s', { timeout: 15_000 })
    await expect(page.getByTestId('local-model-tps')).toHaveText('80')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  })
})
