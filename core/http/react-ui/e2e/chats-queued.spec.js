import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The messages that wait for the model, at the end of the thread. The API is a
// small server in the spec that knows holds, so each moment can be held still:
// a message taken in the middle of an edit, a Stop, the line of an agent.

const AT = '2026-10-25T10:00:00Z'
const LONG = Array.from({ length: 12 }, (_, i) => `Line ${i + 1} of a long message.`).join('\n')

const msg = (id, text, more = {}) => ({ id, text, seq: Number(id.slice(1)), ...more })
const queue = (page) => page.getByTestId('pending-list')
const rows = (page) => page.getByTestId('pending-row')
const box = (page) => page.getByTestId('chat-input')
const editor = (page) => page.getByRole('textbox', { name: 'Edit the queued message' })
const edit = (row) => row.getByRole('button', { name: 'Edit', exact: true }).click()

async function chatWith(page, over = {}) {
  const state = {
    running: true, last_turn: '', waiting: null, pending: [msg('p1', 'use euros')], calls: [], holds: {}, taken: new Set(), expires: 90,
    messages: [{ seq: 1, turn: 1, role: 'user', text: 'compare the quotes', at: AT }], ...over,
  }
  // The model takes what waits, as the server does before a model request.
  state.take = () => {
    const lines = state.pending.map((p, i) => ({ seq: state.messages.length + 1 + i, turn: 1, role: 'user', text: p.text, at: AT }))
    state.pending.forEach(p => state.taken.add(p.id))
    state.messages = [...state.messages, ...lines]
    state.pending = []
  }
  state.did = (method, end) => state.calls.filter(c => c.method === method && c.path.endsWith(end))
  const detail = () => ({
    id: 'c1', title: 'Quotes', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT,
    running: state.running, last_turn: state.last_turn, waiting: state.waiting || undefined,
    pending: state.pending.map(p => ({ ...p, held: !!state.holds[p.id] || p.held })),
  })
  const refuse = (route, id) => (state.taken.has(id)
    ? route.fulfill({ status: 409, json: { error: { type: 'conflict', message: 'the message was already delivered to the model' } } })
    : route.fulfill({ status: 404, json: { error: { type: 'not_found_error', message: 'not found' } } }))
  await mockChat(page)
  // A closed stream: the page reads the chat again on each reconnect.
  await page.route('**/api/chats/c1/events', route => route.abort())
  await page.route(/\/api\/chats\/c1(\/.*)?(\?.*)?$/, async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    const path = url.pathname.slice('/api/chats/c1'.length)
    const body = req.postData() ? req.postDataJSON() : undefined
    if (path === '/events') return route.abort()
    if (req.method() !== 'GET') state.calls.push({ method: req.method(), path: url.pathname, body, hold: url.searchParams.get('hold') })
    const m = path.match(/^\/pending\/([^/]+)(\/hold)?$/)
    if (m) {
      const [, id, hold] = m
      const at = state.pending.find(p => p.id === id)
      if (hold && req.method() === 'DELETE') { delete state.holds[id]; return route.fulfill({ json: { released: true } }) }
      if (!at) return refuse(route, id)
      if (hold) {
        if (at.held) return route.fulfill({ status: 409, json: { error: { type: 'message_held', message: 'held' } } })
        state.holds[id] = 'h1'
        return route.fulfill({ json: { hold: 'h1', expires_in: state.expires, message: at } })
      }
      delete state.holds[id]
      if (req.method() === 'PATCH') state.pending = state.pending.map(p => (p.id === id ? { ...p, text: body.text } : p))
      else state.pending = state.pending.filter(p => p.id !== id)
      return route.fulfill({ json: { ok: true } })
    }
    if (path === '/messages') return route.fulfill({ json: { messages: state.messages } })
    if (path === '/stop') { state.running = false; state.last_turn = 'stopped'; return route.fulfill({ json: { stopped: true } }) }
    if (path === '/stop-waiting') { state.waiting = null; return route.fulfill({ json: {} }) }
    if (path === '/send-now') { state.take(); state.running = true; return route.fulfill({ json: { sent: true } }) }
    if (path === '') return route.fulfill({ json: detail() })
    return route.fallback()
  })
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...detail(), pending: undefined }], persistent: true, files: true } }))
  await page.goto('/app/chats/c1')
  await expect(page.getByTestId('chat-thread')).toContainText('compare the quotes')
  return state
}

test.describe('Queued messages', () => {
  test('are the end of the thread, with one line that says when they go in', async ({ page }) => {
    await chatWith(page, { pending: [msg('p1', 'use euros'), msg('p2', 'add delivery time')] })
    await expect(page.getByTestId('chat-thread').getByTestId('pending-list')).toBeVisible()
    await expect(rows(page)).toHaveText([/use euros/, /add delivery time/])
    await expect(page.getByTestId('queued-status')).toHaveText('2 queued · go in together at the next step')
    await expect(page.getByRole('button', { name: 'Send now' })).toHaveCount(0)
  })

  test('keep the line breaks of a message through an edit, and the server holds it meanwhile', async ({ page }) => {
    const api = await chatWith(page, { pending: [msg('p1', 'first line\nsecond line'), msg('p2', 'after')] })
    await edit(rows(page).first())
    await expect(editor(page)).toBeFocused()
    await expect(editor(page)).toHaveValue('first line\nsecond line')
    await expect.poll(() => api.holds.p1).toBe('h1')
    await expect(page.getByTestId('queued-status')).toContainText('waits until the edit ends')
    await editor(page).press('Shift+Enter')
    await editor(page).pressSequentially('third line')
    await editor(page).press('Enter')
    await expect(editor(page)).toHaveCount(0)
    await expect(rows(page).first()).toContainText('third line')
    expect(api.did('PATCH', '/p1')[0].body).toEqual({ text: 'first line\nsecond line\nthird line', hold: 'h1' })
    await expect(box(page)).toBeFocused()
  })

  test('are released when the edit is discarded, and nothing is sent', async ({ page }) => {
    const api = await chatWith(page)
    await box(page).press('ArrowUp')
    await expect.poll(() => api.holds.p1).toBe('h1')
    await editor(page).fill('changed')
    await editor(page).press('Escape')
    await expect(rows(page)).toHaveText([/use euros/])
    await expect.poll(() => api.did('DELETE', '/p1/hold').map(c => c.hold)).toEqual(['h1'])
    expect(api.did('PATCH', '/p1')).toHaveLength(0)
  })

  test('stay held for as long as the editor is open', async ({ page }) => {
    const api = await chatWith(page, { expires: 1 })
    await edit(rows(page))
    await expect.poll(() => api.did('POST', '/p1/hold').length).toBeGreaterThan(2)
    expect(api.did('POST', '/p1/hold').at(-1).body).toEqual({ hold: 'h1' })
  })

  test('taken in the middle of an edit: the words move to the message box', async ({ page }) => {
    const api = await chatWith(page)
    await edit(rows(page))
    await editor(page).fill('use dollars\nnot euros')
    api.take()
    await expect(page.getByTestId('queued-notice')).toContainText('Your version is below, ready to send', { timeout: 15_000 })
    await expect(box(page)).toHaveValue('use dollars\nnot euros')
    await expect(rows(page)).toHaveCount(0)
    await expect(page.getByTestId('chat-thread')).toContainText('use euros')
    await box(page).fill('')
    await expect(page.getByTestId('queued-notice')).toHaveCount(0)
  })

  test('taken in the middle of an edit with a draft in the box: both texts are kept', async ({ page }) => {
    const api = await chatWith(page)
    await box(page).fill('my draft')
    await edit(rows(page))
    await editor(page).fill('use dollars')
    api.take()
    const notice = page.getByTestId('queued-notice')
    await expect(notice).toContainText('use dollars', { timeout: 15_000 })
    await expect(box(page)).toHaveValue('my draft')
    await notice.getByRole('button', { name: 'Add to the message box' }).click()
    await expect(box(page)).toHaveValue('my draft\n\nuse dollars')
    await expect(notice).toHaveCount(0)
  })

  test('that another window edits cannot be edited here, only removed', async ({ page }) => {
    await chatWith(page, { pending: [msg('p1', 'use euros', { held: true })] })
    await expect(rows(page)).toContainText('Being edited in another window')
    await expect(rows(page).getByRole('button', { name: 'Edit', exact: true })).toHaveCount(0)
    await expect(rows(page).getByRole('button', { name: 'Remove' })).toBeVisible()
  })

  test('fold when there are many, and Remove all asks first', async ({ page }) => {
    const api = await chatWith(page, { pending: Array.from({ length: 9 }, (_, i) => msg(`p${i + 1}`, `message ${i + 1}`)) })
    await expect(rows(page)).toHaveText([/message 8/, /message 9/])
    const fold = page.getByRole('button', { name: '7 earlier messages' })
    await expect(fold).toHaveAttribute('aria-expanded', 'false')
    await fold.click()
    await expect(rows(page)).toHaveCount(9)
    await page.getByRole('button', { name: 'Remove all' }).click()
    const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'))
    await expect(dialog).toContainText('Remove 9 queued messages?')
    expect(api.pending).toHaveLength(9)
    await dialog.getByRole('button', { name: 'Remove all' }).click()
    await expect(queue(page)).toHaveCount(0)
  })

  test('show a long message in five lines with a way to read all of it', async ({ page }) => {
    await chatWith(page, { pending: [msg('p1', LONG)] })
    const text = rows(page).locator('.cx-queued__text')
    const short = (await text.boundingBox()).height
    await rows(page).getByRole('button', { name: 'Show all' }).click()
    expect((await text.boundingBox()).height).toBeGreaterThan(short * 2)
    await rows(page).getByRole('button', { name: 'Show less' }).click()
    await expect.poll(async () => (await text.boundingBox()).height).toBeCloseTo(short, 1)
  })

  test('after a Stop say that a new message sends them too, and Send now saves an open edit first', async ({ page }) => {
    const api = await chatWith(page)
    await page.getByRole('button', { name: 'Stop' }).click()
    await expect(page.getByTestId('queued-status')).toHaveText('On hold: you stopped the turn. A new message sends it too.')
    await expect(box(page)).toHaveAttribute('placeholder', 'Write more, or send what is waiting.')
    await edit(rows(page))
    await editor(page).fill('use dollars')
    await page.getByRole('button', { name: 'Send now' }).click()
    await expect(queue(page)).toHaveCount(0)
    const order = api.calls.filter(c => c.method === 'PATCH' || c.path.endsWith('/send-now')).map(c => c.method)
    expect(order).toEqual(['PATCH', 'POST'])
    // With no event stream here, the page reads the thread at its next reconnect.
    await expect(page.getByTestId('chat-thread')).toContainText('use dollars', { timeout: 15_000 })
  })

  test('in the line of an agent: one notice, no Send now, and Stop waiting', async ({ page }) => {
    await chatWith(page, { running: false, messages: [{ seq: 1, turn: 1, role: 'user', text: 'compare the quotes', at: AT }], waiting: { agent_name: 'Researcher', place: 1, since: AT, going: 2, limit: 2, scope: 'agent' } })
    await expect(page.getByTestId('chat-wait')).toContainText('2 of 2 runs of this agent are active')
    await expect(page.getByRole('button', { name: 'Send now' })).toHaveCount(0)
    await page.getByRole('button', { name: 'Stop waiting' }).click()
    await expect(page.getByTestId('queued-status')).toContainText('On hold')
    await expect(page.getByRole('button', { name: 'Send now' })).toBeVisible()
  })

  test('are counted on the jump button when the reader is further up', async ({ page }) => {
    const messages = Array.from({ length: 40 }, (_, i) => ({ seq: i + 1, turn: 1, role: i % 2 ? 'assistant' : 'user', text: i ? `line ${i}` : 'compare the quotes', at: AT }))
    await chatWith(page, { messages, pending: [msg('p1', 'a'), msg('p2', 'b'), msg('p3', 'c')] })
    await expect(rows(page).last()).toBeInViewport()
    await page.mouse.move(600, 300)
    const jump = page.getByTestId('chat-jump-latest')
    // The page may still settle at the bottom when the first scroll arrives.
    await expect(async () => {
      await page.mouse.wheel(0, -4000)
      await expect(jump).toContainText('3 queued', { timeout: 1000 })
    }).toPass()
    await jump.click()
    await expect(rows(page).last()).toBeInViewport()
  })
})
