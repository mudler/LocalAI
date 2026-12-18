import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The status line under the chat composer, with the API stubbed and the event
// stream faked, so each moment of a turn can be held still: one live state on
// the left, the context meter and its details on the right.

const AT = '2026-10-25T10:00:00Z'
const HISTORY = [
  { seq: 1, turn: 1, role: 'user', text: 'Compare the quotes.', at: AT },
  { seq: 2, turn: 1, role: 'assistant', text: 'The second one is cheapest.', at: AT },
]
const usage = (used, extra = {}) => ({ kind: 'usage', usage: { used, limit: 32768, completion: 180, tokens_per_second: 41.3, ...extra } })

// A worker node as the registry knows it: the events carry the UUID and the name.
const NODE_ID = '3f2a9c1e-0b7d-4e55-9a10-6c2d8e4f7b31'
const NODE_NAME = 'gpu-box-1'

const state = (page) => page.getByTestId('chat-state')
const meter = (page) => page.getByTestId('chat-context-meter')
const bar = (page) => meter(page).locator('.cx-meter__bar')
// The share of the bar that is filled, and where its ticks are, as the page
// set them.
const barVar = (page, name) => bar(page).evaluate((el, n) => el.style.getPropertyValue(n), name)
// The live region of the line (the toast stack is another status region).
const live = (page) => state(page).getByRole('status')
const emit = (page, kind, payload) => page.evaluate(([k, p]) => window.__emit(k, p), [kind, payload])

async function open(page, { running = false, lastTurn = 'done', pending = [], messages = HISTORY, path = '/app/chats/c1' } = {}) {
  await page.addInitScript(() => {
    window.__sources = []
    window.EventSource = class {
      constructor(url) { this.url = url; this.l = {}; window.__sources.push(this); setTimeout(() => this.onopen && this.onopen(), 0) }
      addEventListener(kind, fn) { (this.l[kind] = this.l[kind] || []).push(fn) }
      close() { this.closed = true }
    }
    window.__emit = (kind, payload) => {
      const src = window.__sources.filter((x) => x.url.includes('/api/chats/c1/events') && !x.closed).pop()
      for (const fn of (src && src.l[kind]) || []) fn({ data: JSON.stringify(payload) })
    }
  })
  await mockChat(page)
  const detail = { id: 'c1', title: 'Quotes', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running, last_turn: lastTurn, pending }
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...detail, pending: undefined }], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  if (path === '/app/chats') {
    // The bare address opens Home; the empty chat opens only when the app hands
    // it navigation state, so the test does the same.
    await page.goto('/app')
    await page.evaluate(() => {
      window.history.pushState({ usr: { fresh: true }, key: 'fresh', idx: 1 }, '', '/app/chats')
      window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }))
    })
  } else {
    await page.goto(path)
  }
  await expect(page.getByTestId('chat-foot')).toBeVisible()
  return detail
}

test.describe('Chat status line', () => {
  test('an idle chat is Ready, and the keyboard hint shows only for a focused, empty composer', async ({ page }) => {
    await open(page)
    await expect(state(page)).toHaveAttribute('data-state', 'ready')
    await expect(live(page).filter({ hasText: 'Ready' })).toBeVisible()
    await expect(page.getByTestId('chat-foot-hint')).toHaveCount(0)
    await page.getByTestId('chat-input').focus()
    await expect(page.getByTestId('chat-foot-hint')).toHaveText('Enter to send · Shift+Enter for a new line')
    await page.getByTestId('chat-input').fill('hello')
    await expect(page.getByTestId('chat-foot-hint')).toHaveCount(0)
  })

  test('a running turn names each phase: thinking, a tool, answering', async ({ page }) => {
    await open(page, { running: true, messages: [HISTORY[0]] })
    await emit(page, 'turn_start', { kind: 'turn_start', turn: 1 })
    await expect(state(page)).toHaveAttribute('data-state', 'thinking')
    await expect(state(page)).toHaveAttribute('data-busy', 'true')

    await emit(page, 'tool_start', { kind: 'tool_start', tool: { name: 'read', summary: 'quotes/q2.pdf' } })
    await expect(state(page)).toHaveAttribute('data-state', 'tool')
    await expect(live(page)).toContainText('Reading')
    await expect(live(page)).toContainText('q2.pdf')

    await emit(page, 'tool_end', { kind: 'tool_end', tool: { name: 'read', ok: true, output: 'ok', seq: 2 } })
    await expect(state(page)).toHaveAttribute('data-state', 'thinking')

    await emit(page, 'text', { kind: 'text', text: 'The second ' })
    await expect(state(page)).toHaveAttribute('data-state', 'answering')
    await expect(live(page)).toHaveText('Answering')
  })

  test('only the current serving call is named; a queued send does not replace it', async ({ page }) => {
    const detail = await open(page, { running: true })
    const call = { run_id: 'run', call_id: 'first' }
    await emit(page, 'turn_start', { run_id: 'run' })
    await emit(page, 'inference_started', call)
    await emit(page, 'usage', usage(120, { node: 'previous' }))
    await emit(page, 'inference_routed', { ...call, run_id: 'stale', node: 'wrong' })
    await expect(live(page)).not.toContainText('Node:')
    await emit(page, 'inference_routed', { ...call, node: 'worker-1' })
    await expect(live(page)).toHaveText('Generating · Node: worker-1')
    await page.route('**/api/chats/c1/messages', route => {
      if (route.request().method() !== 'POST') return route.fallback()
      detail.pending = [{ id: 'p1', text: 'Next question', seq: 3 }]
      return route.fulfill({ json: { started: false, queued: true } })
    })
    await page.getByTestId('chat-input').fill('Next question')
    await page.getByTestId('chat-input').press('Enter')
    await expect(page.getByTestId('pending-row')).toContainText('Next question')
    await expect(live(page)).toHaveText('Generating · Node: worker-1')
    await emit(page, 'inference_finished', { ...call, success: true })
    await expect(live(page)).toContainText('Last served by: worker-1')
    const next = { ...call, call_id: 'after-tool' }
    await emit(page, 'inference_started', next)
    await emit(page, 'inference_routed', { ...call, node: 'late' })
    await emit(page, 'inference_finished', { ...call, success: true })
    await expect(live(page)).toHaveText('Thinking')
    // Undisclosed call: neither usage nor a successful finish supplies a hint.
    detail.running = false
    detail.pending = []
    await emit(page, 'inference_finished', { ...next, success: true })
    await emit(page, 'turn_end', {})
    await expect(live(page)).toHaveText('Ready')
  })

  test('a tool follow-up can change workers before any usage arrives', async ({ page }) => {
    await open(page, { running: true })
    const first = { run_id: 'turn', call_id: 'before-tool' }
    const next = { run_id: 'turn', call_id: 'after-tool' }
    await emit(page, 'turn_start', { run_id: 'turn' })
    await emit(page, 'inference_started', first)
    await emit(page, 'inference_routed', { ...first, node: 'worker-A' })
    await expect(live(page)).toHaveText('Generating · Node: worker-A')
    await emit(page, 'inference_finished', { ...first, success: true })
    await emit(page, 'tool_start', { tool: { name: 'read', summary: 'notes' } })
    await emit(page, 'tool_end', { tool: { name: 'read', ok: true, seq: 2 } })
    await emit(page, 'inference_started', next)
    await expect(live(page)).not.toContainText('worker-A')
    await emit(page, 'inference_routed', { ...next, node: 'worker-B' })
    await expect(live(page)).toHaveText('Generating · Node: worker-B')
    await emit(page, 'inference_finished', { ...next, success: true })
    await expect(live(page)).toContainText('Last served by: worker-B')
  })

  test('late error and end from A cannot fail or close run B', async ({ page }) => {
    const detail = await open(page, { running: true })
    await page.evaluate(() => {
      const send = window.__emit
      send('turn_start', { run_id: 'A' })
      send('turn_start', { run_id: 'B' })
      send('inference_started', { run_id: 'B', call_id: '1' })
      send('error', { run_id: 'A', text: 'Late interruption of A', code: 'unknown' })
      send('turn_end', { run_id: 'A' })
      send('inference_routed', { run_id: 'B', call_id: '1', node: 'worker-B' })
    })
    await expect(live(page)).toHaveText('Generating · Node: worker-B')
    await expect(page.getByText('Late interruption of A', { exact: false })).toHaveCount(0)
    detail.running = false
    await emit(page, 'inference_finished', { run_id: 'B', call_id: '1', success: true })
    await emit(page, 'turn_end', { run_id: 'B' })
    await expect(live(page)).toHaveText('Ready · Last served by: worker-B')
  })

  test('after resync, a replayed end for A does not block B without a turn_start', async ({ page }) => {
    const detail = await open(page, { running: true })
    const a = { run_id: 'A', call_id: '1' }
    const b = { ...a, run_id: 'B' }
    await emit(page, 'inference_started', a)
    await emit(page, 'inference_routed', { ...a, node: 'worker-A' })
    await expect(live(page)).toHaveText('Generating · Node: worker-A')
    await emit(page, 'resync', {})
    detail.running = false
    await emit(page, 'turn_end', a)
    await emit(page, 'inference_started', a)
    await emit(page, 'inference_routed', { ...a, node: 'stale' })
    await expect(live(page)).toHaveText('Ready')
    detail.running = true
    await emit(page, 'inference_started', b)
    await emit(page, 'turn_end', a)
    await emit(page, 'inference_routed', { ...b, node: 'worker-B' })
    await expect(live(page)).toHaveText('Generating · Node: worker-B')
    detail.running = false
    await emit(page, 'inference_finished', { ...b, success: true })
    await emit(page, 'turn_end', b)
    await expect(live(page)).toHaveText('Ready · Last served by: worker-B')
  })

  test('cancellation and resync discard live metadata, including delayed finishes', async ({ page }) => {
    const detail = await open(page, { running: true })
    const a = { run_id: 'run', call_id: 'a' }
    await emit(page, 'inference_started', a)
    await emit(page, 'inference_routed', { ...a, node: 'first' })
    await expect(live(page)).toContainText('Node: first')
    await emit(page, 'resync', {})
    await emit(page, 'inference_finished', { ...a, success: true })
    await expect(live(page)).toHaveText('Thinking')
    const b = { ...a, call_id: 'b' }
    await emit(page, 'inference_started', b)
    await emit(page, 'inference_routed', { ...b, node: 'second' })
    await expect(live(page)).toContainText('Node: second')
    await page.route('**/api/chats/c1/stop', route => {
      detail.running = false
      detail.last_turn = 'stopped'
      return route.fulfill({ json: { stopped: true } })
    })
    await page.getByTestId('chat-stop').click()
    await expect(live(page)).toHaveText('Stopped')
    await emit(page, 'inference_finished', { ...b, success: true })
    await emit(page, 'turn_end', {})
    await expect(live(page)).toHaveText('Stopped')
  })

  test('switching chats ignores a delayed event from the closed stream', async ({ page }) => {
    const detail = await open(page, { running: true })
    const call = { run_id: 'r', call_id: 'c' }
    await emit(page, 'inference_started', call)
    await emit(page, 'inference_routed', { ...call, node: 'first' })
    await expect(live(page)).toContainText('Node: first')
    await page.route('**/api/chats/c2', route => route.fulfill({ json: { ...detail, id: 'c2' } }))
    await page.route('**/api/chats/c2/messages*', route => route.fulfill({ json: { messages: HISTORY } }))
    await page.evaluate(() => {
      window.history.pushState({}, '', '/app/chats/c2')
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    await expect(live(page)).toHaveText('Thinking')
    // Use colliding call ids so the source guard, not a call mismatch, rejects it.
    await page.evaluate(call => {
      const old = window.__sources.findLast(src => src.url.includes('/c1/events') && src.closed)
      const current = window.__sources.findLast(src => src.url.includes('/c2/events') && !src.closed)
      for (const fn of current.l.inference_started) fn({ data: JSON.stringify(call) })
      for (const fn of old.l.inference_routed) fn({ data: JSON.stringify({ ...call, node: 'late' }) })
    }, call)
    await expect(live(page)).toHaveText('Thinking')
  })

  test('a failed, an interrupted and a stopped turn each have a word and an icon', async ({ page }) => {
    await open(page, { lastTurn: 'failed', messages: [HISTORY[0]] })
    await expect(state(page)).toHaveAttribute('data-state', 'failed')
    await expect(live(page)).toContainText('Failed')
    // The banner in the thread says the rest; the line does not repeat it.
    await expect(live(page)).not.toContainText('The last turn failed.')
    await expect(state(page).locator('svg[data-icon="alert-circle"]')).toBeVisible()
  })

  test('an interrupted turn says so with its sentence', async ({ page }) => {
    await open(page, { lastTurn: 'interrupted' })
    await expect(live(page)).toContainText('Interrupted')
    await expect(live(page)).toContainText('The last turn was interrupted.')
    await expect(state(page).locator('svg[data-icon="warning"]')).toBeVisible()
  })

  test('a turn that reached the step limit is paused, and Continue sends a message that goes on', async ({ page }) => {
    await open(page, { lastTurn: 'paused' })
    await expect(state(page)).toHaveAttribute('data-state', 'paused')
    await expect(state(page)).toHaveAttribute('data-tone', 'warn')
    // After a reload the page has not seen the event: no number, still clear.
    await expect(live(page)).toContainText('Paused')
    await expect(live(page)).toContainText('at the step limit')
    await expect(state(page).locator('svg[data-icon="pause"]')).toBeVisible()
    // The paused event names the limit.
    await emit(page, 'paused', { kind: 'paused', steps: 40 })
    await expect(live(page)).toContainText('after 40 steps')

    const posted = []
    const marks = []
    await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, (route) => {
      if (route.request().method() !== 'POST') return route.fallback()
      posted.push(route.request().postDataJSON())
      marks.push(route.request().headers()['x-localai-typed'])
      return route.fulfill({ json: { started: true } })
    })
    const button = page.getByTestId('chat-continue')
    await expect(button).toHaveText('Continue')
    await button.click()
    await expect.poll(() => posted.length).toBe(1)
    expect(posted[0].text).toBe('Continue from where you stopped.')
    // Only words from the composer say that a person typed them: in a messaging
    // chat that mark gives a message the MCP and LocalAI tools.
    await page.getByTestId('chat-input').fill('and now?')
    await page.getByTestId('chat-input').press('Enter')
    await expect.poll(() => posted.length).toBe(2)
    expect(marks).toEqual([undefined, 'true'])
  })

  test('a done turn has no Continue button', async ({ page }) => {
    await open(page)
    await expect(state(page)).toHaveAttribute('data-state', 'ready')
    await expect(page.getByTestId('chat-continue')).toHaveCount(0)
  })

  test('messages left after a stop make the chat wait for you', async ({ page }) => {
    await open(page, { lastTurn: 'stopped', pending: [{ id: 'p1', text: 'use euros', seq: 3 }] })
    await expect(state(page)).toHaveAttribute('data-state', 'waiting')
    await expect(live(page)).toContainText('Waiting for you')
    await expect(live(page)).toContainText('1 message waiting')
  })

  test('the meter is a button that opens what the last request used, and Escape returns to it', async ({ page }) => {
    await open(page)
    await expect(meter(page)).toHaveCount(0)
    await emit(page, 'usage', usage(12345, { model: 'qwen3-8b', prompt_ms: 240 }))
    await expect(meter(page).locator('.cx-meter__text')).toHaveText('12.3k / 32.8k tokens')
    await expect(page.getByTestId('chat-meter-left')).toHaveText('20.4k left')
    await expect(meter(page)).toContainText('41 tok/s')
    await expect(meter(page)).toHaveAttribute('data-tone', 'ok')
    await expect(meter(page)).toHaveAttribute('aria-label', /^12\.3k \/ 32\.8k tokens \(38%\) · 20\.4k left · 41 tok\/s/)
    // A bar a reader can see: wide and tall enough, filled to the share, with
    // ticks where the meter warns and where it is hot.
    const box = await bar(page).boundingBox()
    expect(box.width).toBeGreaterThanOrEqual(90)
    expect(box.height).toBeGreaterThanOrEqual(6)
    expect(await barVar(page, '--cx-fill')).toBe('0.38')
    expect(await barVar(page, '--cx-warn')).toBe('0.8')
    expect(await barVar(page, '--cx-hot')).toBe('0.9')
    // The speed is not in the live region: a new figure is not announced.
    await expect(live(page)).not.toContainText('tok/s')

    await meter(page).click()
    await expect(meter(page)).toHaveAttribute('aria-expanded', 'true')
    const details = page.getByRole('dialog', { name: 'Context and speed' })
    await expect(details.getByTestId('chat-meter-context')).toHaveText('12,345 of 32,768 tokens')
    await expect(details.getByTestId('chat-meter-left-detail')).toHaveText('20,423 left')
    await expect(details.getByTestId('chat-meter-model')).toContainText('qwen3-8b')
    await expect(details.getByTestId('chat-meter-backend')).toContainText('llama-cpp')
    await expect(details.getByTestId('chat-meter-in')).toContainText('12,345')
    await expect(details.getByTestId('chat-meter-out')).toContainText('180')
    await expect(details.getByTestId('chat-meter-prompt')).toContainText('0.2 s')
    await expect(details.getByTestId('chat-meter-node')).toHaveCount(0)
    await expect(details.getByTestId('chat-meter-near-full')).toHaveCount(0)

    await page.keyboard.press('Escape')
    await expect(details).toHaveCount(0)
    await expect(meter(page)).toBeFocused()
  })

  test('Escape closes the details of a running turn without stopping the turn', async ({ page }) => {
    let stops = 0
    await page.route('**/api/chats/c1/stop', route => { stops++; return route.fulfill({ json: { stopped: true } }) })
    await open(page, { running: true, messages: [HISTORY[0]] })
    await emit(page, 'turn_start', { kind: 'turn_start', turn: 1 })
    await emit(page, 'usage', usage(8200))
    await meter(page).click()
    await expect(page.getByRole('dialog', { name: 'Context and speed' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog', { name: 'Context and speed' })).toHaveCount(0)
    await page.waitForTimeout(300)
    expect(stops).toBe(0)
    await expect(state(page)).toHaveAttribute('data-busy', 'true')
  })

  test('near the limit the meter warns, and the details say what happens next', async ({ page }) => {
    await open(page)
    await emit(page, 'usage', usage(27500, { node: 'worker-2' }))
    await expect(meter(page)).toHaveAttribute('data-tone', 'warn')
    await expect(meter(page).locator('svg[data-icon="warning"]')).toBeVisible()
    await expect(page.getByTestId('chat-meter-left')).toHaveText('5.3k left')
    expect(await barVar(page, '--cx-fill')).toBe('0.84')
    await emit(page, 'usage', usage(31900, { node: 'worker-2' }))
    await expect(meter(page)).toHaveAttribute('data-tone', 'err')
    await meter(page).click()
    const details = page.getByRole('dialog', { name: 'Context and speed' })
    await expect(details.getByTestId('chat-meter-near-full')).toContainText('compacts the older part')
    await expect(details.getByTestId('chat-meter-node')).toContainText('worker-2')
    // Two requests with a speed: the average shows.
    await expect(details.getByTestId('chat-meter-avg')).toContainText('41 tok/s')
  })

  test('a full context leaves nothing, not a negative count', async ({ page }) => {
    await open(page)
    await emit(page, 'usage', usage(40000))
    await expect(meter(page)).toHaveAttribute('data-tone', 'err')
    await expect(page.getByTestId('chat-meter-left')).toHaveText('0 left')
    expect(await barVar(page, '--cx-fill')).toBe('1')
  })

  test('with no known limit the meter shows only the count used, without a bar', async ({ page }) => {
    await open(page)
    await emit(page, 'usage', usage(900, { limit: 0 }))
    await expect(meter(page).locator('.cx-meter__text')).toHaveText('900 tokens')
    await expect(meter(page)).toHaveAttribute('data-limit', 'unknown')
    await expect(meter(page)).toHaveAttribute('data-tone', 'ok')
    await expect(bar(page)).toHaveCount(0)
    await expect(page.getByTestId('chat-meter-left')).toHaveCount(0)
    await meter(page).click()
    const details = page.getByRole('dialog', { name: 'Context and speed' })
    await expect(details.getByTestId('chat-meter-context')).toHaveText('900 tokens')
    await expect(details.getByTestId('chat-meter-left-detail')).toHaveCount(0)
  })

  test('a new chat keeps the line quiet', async ({ page }) => {
    await open(page, { path: '/app/chats' })
    await expect(state(page)).toHaveAttribute('data-quiet', 'true')
    await expect(live(page).filter({ hasText: 'Ready' })).toBeHidden()
  })
})

test.describe('Chat status line on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('stays on one line with the word and a percentage, and the details open in a sheet', async ({ page }) => {
    await open(page, { lastTurn: 'interrupted' })
    await emit(page, 'usage', usage(12345))
    await expect(meter(page)).toBeVisible()
    await expect(meter(page).locator('.cx-meter__short')).toHaveText('38%')
    await expect(meter(page).locator('.cx-meter__text')).toBeHidden()
    // The bar and what is left stay; the speed goes to the sheet.
    await expect(bar(page)).toBeVisible()
    await expect(page.getByTestId('chat-meter-left')).toHaveText('20.4k left')
    await expect(page.getByTestId('chat-speed')).toBeHidden()
    const box = await page.getByTestId('chat-foot').boundingBox()
    expect(box.height).toBeLessThanOrEqual(32)
    await meter(page).click()
    await expect(page.getByTestId('chat-meter-sheet')).toBeVisible()
    await expect(page.getByTestId('chat-meter-context')).toHaveText('12,345 of 32,768 tokens')
    await expect(page.getByTestId('chat-meter-left-detail')).toHaveText('20,423 left')
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('chat-meter-sheet')).toHaveCount(0)
    await expect(meter(page)).toBeFocused()
  })

  test('with no known limit the count keeps its word', async ({ page }) => {
    await open(page)
    await emit(page, 'usage', usage(900, { limit: 0 }))
    await expect(meter(page).locator('.cx-meter__text')).toHaveText('900 tokens')
    await expect(meter(page).locator('.cx-meter__text')).toBeVisible()
    await expect(meter(page).locator('.cx-meter__short')).toBeHidden()
  })
})

for (const width of [1280, 390]) {
  for (const theme of ['light', 'dark']) {
    test(`long serving node name leaves room for the meter and Continue (${width}px, ${theme})`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 844 })
      await page.addInitScript(mode => localStorage.setItem('localai.theme', mode), theme)
      const detail = await open(page, { running: true })
      const call = { run_id: 'r', call_id: 'c' }
      const node = 'worker-' + '0123456789abcdef'.repeat(8)
      await emit(page, 'usage', usage(12345))
      await emit(page, 'inference_started', call)
      await emit(page, 'inference_routed', { ...call, node: NODE_ID, node_name: node })
      const hint = live(page).locator('.cx-foot__node')
      await expect(hint).toContainText(node)
      expect(await hint.evaluate(el => el.clientWidth > 0 && el.clientWidth < el.scrollWidth)).toBe(true)
      await info.attach('generating', { body: await page.screenshot(), contentType: 'image/png' })
      detail.running = false
      detail.last_turn = 'paused'
      await emit(page, 'inference_finished', { ...call, success: true })
      await emit(page, 'turn_end', {})
      await expect(hint).toContainText('Last served by: ' + node)
      const button = page.getByTestId('chat-continue')
      await expect(button).toBeInViewport()
      const continuation = await button.boundingBox()
      const reading = await meter(page).boundingBox()
      expect(continuation.x + continuation.width).toBeLessThanOrEqual(reading.x)
    })
  }
}

test.describe('Chat serving node', () => {
  const call = { run_id: 'r', call_id: 'c' }

  test('shows the node by name, with a link to its page and the ID as the title', async ({ page }) => {
    const detail = await open(page, { running: true })
    await emit(page, 'inference_started', call)
    await emit(page, 'inference_routed', { ...call, node: NODE_ID, node_name: NODE_NAME })
    await expect(live(page)).toHaveText(`Generating · Node: ${NODE_NAME}`)
    const link = live(page).getByRole('link', { name: NODE_NAME })
    await expect(link).toHaveAttribute('href', `/app/nodes/${NODE_ID}`)
    await expect(link).toHaveAttribute('title', NODE_ID)
    await expect(live(page)).not.toContainText(NODE_ID)
    detail.running = false
    await emit(page, 'usage', usage(12345, { node: NODE_ID, node_name: NODE_NAME }))
    await emit(page, 'inference_finished', { ...call, success: true })
    await emit(page, 'turn_end', {})
    await expect(live(page)).toHaveText(`Ready · Last served by: ${NODE_NAME}`)
    // The details of the last request name the node the same way.
    await meter(page).click()
    const row = page.getByTestId('chat-meter-node')
    await expect(row).toContainText(NODE_NAME)
    await expect(row.getByRole('link', { name: NODE_NAME })).toHaveAttribute('href', `/app/nodes/${NODE_ID}`)
    await page.keyboard.press('Escape')
    await page.route(`**/api/nodes/${NODE_ID}*`, route => route.fulfill({ json: { id: NODE_ID, name: NODE_NAME, status: 'healthy' } }))
    await link.click()
    await expect(page).toHaveURL(new RegExp(`/app/nodes/${NODE_ID}$`))
  })

  test('falls back to a short ID when the server sends no name', async ({ page }) => {
    await open(page, { running: true })
    await emit(page, 'inference_started', call)
    await emit(page, 'inference_routed', { ...call, node: NODE_ID })
    await expect(live(page)).toHaveText('Generating · Node: 3f2a9c1e')
    await expect(live(page).getByRole('link', { name: '3f2a9c1e' })).toHaveAttribute('title', NODE_ID)
  })

  test('a user who cannot open the node page gets the name as plain text', async ({ page }) => {
    await page.route('**/api/auth/status', route => route.fulfill({ json: {
      authEnabled: true, staticApiKeyRequired: false, providers: ['local'], hasUsers: true,
      user: { id: 'u1', name: 'Sam', role: 'user', permissions: { chats: true } },
    } }))
    await open(page, { running: true })
    await emit(page, 'inference_started', call)
    await emit(page, 'inference_routed', { ...call, node: NODE_ID, node_name: NODE_NAME })
    await expect(live(page)).toHaveText(`Generating · Node: ${NODE_NAME}`)
    await expect(live(page).getByRole('link')).toHaveCount(0)
    await expect(live(page).getByTestId('chat-node')).toHaveAttribute('title', NODE_ID)
  })
})
