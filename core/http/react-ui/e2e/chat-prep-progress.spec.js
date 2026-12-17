import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The status an add-on reports while it prepares something for a running call
// (an image it downloads, for example). The API is stubbed and the event stream
// faked, so each moment can be held still.

const AT = '2026-11-24T10:00:00Z'
const CHAT = { id: 'n1', title: 'Progress', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, pending: [] }
const SHOTS = process.env.PREP_SHOT_DIR

const emit = (page, kind, payload) => page.evaluate(([k, p]) => window.__emit(k, p), [kind, payload])
const start = (page, id, summary) => emit(page, 'tool_start', { kind: 'tool_start', tool: { call_id: id, name: 'bash', summary } })
const progress = (page, id, p) => emit(page, 'tool_progress', { kind: 'tool_progress', tool: { call_id: id, progress: p } })

async function open(page, { turnStart = true } = {}) {
  await page.addInitScript(() => {
    window.__sources = []
    window.EventSource = class {
      constructor(url) { this.url = url; this.l = {}; window.__sources.push(this); setTimeout(() => this.onopen && this.onopen(), 0) }
      addEventListener(kind, fn) { (this.l[kind] = this.l[kind] || []).push(fn) }
      close() { this.closed = true }
    }
    window.__emit = (kind, payload) => {
      const src = window.__sources.filter((x) => x.url.includes('/api/chats/n1/events') && !x.closed).pop()
      for (const fn of (src && src.l[kind]) || []) fn({ data: JSON.stringify(payload) })
    }
  })
  await mockChat(page)
  await page.route(/\/api\/chats\/n1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: [{ seq: 1, turn: 1, role: 'user', text: 'convert the video', at: AT }] } }))
  await page.route('**/api/chats/n1/tools', route => route.fulfill({ json: { addons: [], servers: [], connectors: [], off: [], builtins: [] } }))
  await page.route('**/api/chats/n1/addons', route => route.fulfill({ json: { addons: [] } }))
  await page.route('**/api/chats/n1', route => route.fulfill({ json: { ...CHAT, running: true } }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...CHAT, running: true, pending: undefined }], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.goto('/app/chats/n1')
  await expect(page.getByTestId('chat-thread')).toBeVisible()
  await page.waitForFunction(() => window.__sources.some((s) => s.url.includes('/api/chats/n1/events')))
  if (turnStart) await emit(page, 'turn_start', { kind: 'turn_start', turn: 1 })
}

async function shot(page, name) {
  if (!SHOTS) return
  for (const theme of ['light', 'dark']) {
    await page.evaluate(t => document.documentElement.setAttribute('data-theme', t), theme)
    await page.waitForTimeout(400)
    await page.getByTestId('chat-flow').screenshot({ path: `${SHOTS}/${name}-${theme}.png` })
    await page.screenshot({ path: `${SHOTS}/${name}-${theme}-page.png` })
  }
}

const MESSAGE = 'Preparing the Media image'

test.describe('Preparation progress of a running call', () => {
  test('is a labelled progress bar, aligned with the text of its call', async ({ page }) => {
    await open(page)
    await start(page, 'a', 'ffmpeg -i in.mov out.mp4')
    await progress(page, 'a', { message: MESSAGE, percent: 40 })
    const bar = page.getByRole('progressbar', { name: MESSAGE })
    await expect(bar).toHaveAttribute('aria-valuenow', '40')
    await expect(bar).toHaveClass(/dk-progress/)
    const block = page.getByTestId('prep-progress')
    await expect(block).toContainText('40%')
    await shot(page, 'known')
    const label = await block.getByText(MESSAGE).boundingBox()
    const line = await page.getByTestId('chat-step').locator('.cx-step__line').boundingBox()
    expect(Math.abs(label.x - line.x)).toBeLessThanOrEqual(1)
  })

  test('has no value when the percentage is not known, and stays still with reduced motion', async ({ page }) => {
    await open(page)
    await start(page, 'a', 'ffmpeg -i in.mov out.mp4')
    await progress(page, 'a', { message: MESSAGE })
    const bar = page.getByRole('progressbar', { name: MESSAGE })
    await expect(bar).toHaveAttribute('data-indeterminate', '')
    await expect(bar).not.toHaveAttribute('aria-valuenow')
    await shot(page, 'unknown')
    await page.emulateMedia({ reducedMotion: 'reduce' })
    const fill = bar.locator('.dk-progress-bar')
    await expect(fill).toHaveCSS('animation-name', 'none')
    const [a, b] = [await fill.boundingBox(), await bar.boundingBox()]
    expect(Math.abs(a.width - b.width)).toBeLessThanOrEqual(2)
  })

  test('turns to the ok tone at 100 and leaves with the call', async ({ page }) => {
    await open(page)
    await start(page, 'a', 'ls')
    await progress(page, 'a', { message: MESSAGE, percent: 100 })
    await expect(page.getByRole('progressbar', { name: MESSAGE })).toHaveClass(/dk-progress--ok/)
    await shot(page, 'done')
    await emit(page, 'tool_end', { kind: 'tool_end', tool: { call_id: 'a', name: 'bash', summary: 'ls', ok: false, output: 'the image could not be pulled', seq: 0 } })
    await expect(page.getByTestId('prep-progress')).toHaveCount(0)
    await shot(page, 'failed')
  })

  test('truncates a long name on a narrow screen, with the percentage in view', async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 740 })
    await open(page)
    const long = 'Preparing the Scientific computing with every optional toolchain and runtime image'
    await start(page, 'a', 'python3 analyse.py --input measurements-of-the-whole-year.csv')
    await progress(page, 'a', { message: long, percent: 40 })
    const text = page.getByTestId('prep-progress').getByText(long)
    await expect(text).toHaveAttribute('title', long)
    await shot(page, 'narrow')
    expect(await text.evaluate(el => el.scrollWidth > el.clientWidth && getComputedStyle(el).textOverflow === 'ellipsis')).toBe(true)
    const pct = await page.getByTestId('prep-progress').getByText('40%').boundingBox()
    expect(pct.x + pct.width).toBeLessThanOrEqual(360)
  })

  test('shows the files being prepared on a background job start, and clears it on success', async ({ page }) => {
    await open(page)
    const status = 'Preparing files and starting the sandbox (2m4s)'
    await emit(page, 'tool_start', { kind: 'tool_start', tool: { call_id: 'j', name: 'job', summary: 'make test' } })
    await progress(page, 'j', { message: status })
    await expect(page.getByRole('progressbar', { name: status })).toBeVisible()
    await shot(page, 'preparing-files')
    await emit(page, 'tool_end', { kind: 'tool_end', tool: { call_id: 'j', name: 'job', summary: 'make test', ok: true, output: 'started', seq: 0 } })
    await expect(page.getByTestId('prep-progress')).toHaveCount(0)
  })

  test('shows a running call that a newly opened stream is given, once', async ({ page }) => {
    // A page that opens during a call gets the call and its status with no
    // turn_start, and the live start can arrive as well.
    await open(page, { turnStart: false })
    await start(page, 'a', 'ls')
    await progress(page, 'a', { message: MESSAGE })
    await expect(page.getByRole('progressbar', { name: MESSAGE })).toBeVisible()
    await start(page, 'a', 'ls')
    await expect(page.getByTestId('chat-step')).toHaveCount(1)
    await expect(page.getByRole('progressbar', { name: MESSAGE })).toBeVisible()
  })

  test('clears the status when the turn is stopped', async ({ page }) => {
    await open(page)
    await start(page, 'a', 'ls')
    await progress(page, 'a', { message: MESSAGE })
    await expect(page.getByTestId('prep-progress')).toBeVisible()
    await emit(page, 'turn_end', { kind: 'turn_end', turn: 1, code: 'cancelled' })
    await expect(page.getByTestId('prep-progress')).toHaveCount(0)
  })

  test('lines up inside a group of calls', async ({ page }) => {
    await open(page)
    await start(page, 'a', 'ls')
    await start(page, 'b', 'ffmpeg -i in.mov out.mp4')
    await progress(page, 'b', { message: MESSAGE, percent: 65 })
    await expect(page.getByRole('progressbar', { name: MESSAGE })).toBeVisible()
    await shot(page, 'group')
  })
})
