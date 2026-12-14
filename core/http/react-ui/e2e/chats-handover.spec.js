import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// A sub-agent that is a job of a saved agent: it waits for an answer or an
// approval, and the person gives it in the sub-agents list. The API is stubbed;
// the server side is tested in Go. IDs and names are invented.

const AT = '2026-10-31T09:00:00Z'
const SHOTS = process.env.UI_SHOTS_DIR

const HISTORY = [
  { seq: 1, turn: 1, role: 'user', text: 'Hand the research to the Researcher.', at: AT },
  { seq: 2, turn: 1, role: 'assistant', text: 'Handed over.', at: AT },
]

const request = (extra) => ({ status: 'open', expires: '2026-11-01T09:00:00Z', ...extra })
const QUESTION = request({ code: 'Q1AB', kind: 'question', text: '<img src=x onerror=alert(1)> only 2025 onwards?' })
const APPROVAL = request({ code: 'AP2C', kind: 'approval', text: 'Write a doc (acme/docs)\n- title: <b>Q3 plan</b>', connection: 'Team notes' })
const WEB = request({ code: 'WB3D', kind: 'web', text: 'Delete a row' })

const run = (id, state, requests, extra = {}) => ({
  id, title: `Sub-agent Researcher: ${id}`, created: AT, updated: AT, running: false, last_turn: 'done',
  handover: { code: 'K7PQ', state, requests }, ...extra,
})

// The server, in memory: the runs of chat c1 and the calls the page made. An
// accepted call removes the request, as the server does.
async function serve(page, { runs, refuse } = {}) {
  const s = { runs: structuredClone(runs), calls: [] }
  await mockChat(page)
  const detail = { id: 'c1', title: 'Research', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: 'done', pending: [] }
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: HISTORY } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [detail], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.route(/\/api\/chats\/c1\/agents(\?.*)?$/, route => route.fulfill({ json: { sub_agents: s.runs, running: s.runs.filter(r => r.running).length, background_limit: 4 } }))
  await page.route(/\/api\/chats\/c1\/agents\/[a-z0-9]+\/(answer|approve|stop)$/, (route) => {
    const req = route.request()
    const [agent, action] = new URL(req.url()).pathname.split('/').slice(-2)
    const body = req.postDataJSON()
    s.calls.push({ agent, action, body, confirm: req.headers()['x-localai-confirm'] })
    if (refuse) return route.fulfill({ status: 409, json: { error: { message: refuse } } })
    const found = s.runs.find(r => r.id === agent)
    if (action === 'stop') found.handover = { ...found.handover, state: 'stopped', requests: [] }
    else found.handover.requests = found.handover.requests.filter(r => r.code !== body.request)
    return route.fulfill({ json: {} })
  })
  await page.goto('/app/chats/c1')
  await expect(page.getByTestId('chat-message').nth(1)).toBeVisible()
  return s
}

async function shot(page, name) {
  if (!SHOTS) return
  await page.waitForTimeout(500) // the list opens with a short fade
  await page.screenshot({ path: `${SHOTS}/handover-${name}.png` })
}

async function openList(page) {
  await page.getByTestId('chat-subagents-button').click()
}

for (const [name, size] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]]) {
  test.describe(`handover jobs, ${name}`, () => {
    test.use({ viewport: size })

    test('a waiting job counts on the chip, shows its question as text and posts the answer', async ({ page }) => {
      const s = await serve(page, { runs: [run('s1', 'waiting_answer', [QUESTION])] })
      await expect(page.getByTestId('chat-subagents-count')).toHaveText('1')
      await expect(page.getByTestId('chat-subagents-button').locator('.home-dot')).toHaveCount(1)
      await openList(page)
      const row = page.getByTestId('chat-subagent')
      await expect(row).toContainText('Waiting for you')
      await expect(row.getByRole('button', { name: 'Stop' })).toBeVisible()
      const req = row.getByTestId('chat-subagent-request')
      await expect(req).toContainText('<img src=x onerror=alert(1)> only 2025 onwards?')
      await expect(req.locator('img')).toHaveCount(0)
      const answer = req.getByRole('button', { name: 'Answer', exact: true })
      await expect(answer).toBeDisabled()
      await req.getByRole('textbox').fill('Yes, from 2025.')
      await shot(page, `question-${name}`)
      await req.getByRole('textbox').press('Enter')
      await expect(row.getByTestId('chat-subagent-request')).toHaveCount(0)
      expect(s.calls).toEqual([{ agent: 's1', action: 'answer', body: { request: 'Q1AB', text: 'Yes, from 2025.' }, confirm: undefined }])
    })

    test('a change is approved or denied with the confirmation header', async ({ page }) => {
      const s = await serve(page, { runs: [run('s1', 'waiting_approval', [APPROVAL, WEB])] })
      await openList(page)
      const reqs = page.getByTestId('chat-subagent-request')
      await expect(reqs).toHaveCount(2)
      await expect(reqs.nth(0)).toContainText('- title: <b>Q3 plan</b>')
      await expect(reqs.nth(0).locator('b')).toHaveCount(0)
      await expect(reqs.nth(0)).toContainText('Connection: Team notes')
      // Every change says, outside the box that scrolls, that it is a summary.
      for (const i of [0, 1]) {
        const whole = reqs.nth(i).getByRole('link', { name: 'This is a summary. See the Add-ons page for the whole change.' })
        await expect(whole).toBeVisible()
        await expect(whole).toHaveAttribute('href', /\/app\/addons$/)
      }
      await shot(page, `approval-${name}`)
      await reqs.nth(0).getByRole('button', { name: 'Approve' }).click()
      await expect(reqs).toHaveCount(1)
      await reqs.nth(0).getByRole('button', { name: 'Deny' }).click()
      await expect(reqs).toHaveCount(0)
      expect(s.calls).toEqual([
        { agent: 's1', action: 'approve', body: { request: 'AP2C', approve: true }, confirm: 'AP2C' },
        { agent: 's1', action: 'approve', body: { request: 'WB3D', approve: false }, confirm: 'WB3D' },
      ])
    })

    test('a waiting job can be stopped', async ({ page }) => {
      const s = await serve(page, { runs: [run('s1', 'waiting_approval', [APPROVAL])] })
      await openList(page)
      const row = page.getByTestId('chat-subagent')
      await row.getByRole('button', { name: 'Stop' }).click()
      await expect(row.getByTestId('chat-subagent-request')).toHaveCount(0)
      await expect(row.getByRole('button', { name: 'Stop' })).toHaveCount(0)
      await expect(row).toContainText('Stopped')
      await expect(row).not.toContainText('Done')
      await expect(page.getByTestId('chat-subagents-button').locator('.home-dot')).toHaveCount(0)
      expect(s.calls.map(c => c.action)).toEqual(['stop'])
    })

    test('a refused answer says why and keeps what was typed', async ({ page }) => {
      await serve(page, { runs: [run('s1', 'waiting_answer', [QUESTION])], refuse: 'the request is not open' })
      await openList(page)
      const req = page.getByTestId('chat-subagent-request')
      await req.getByRole('textbox').fill('Too late')
      await req.getByRole('button', { name: 'Answer', exact: true }).click()
      // Neither way of sending reaches the composer around the list.
      await expect(page.getByTestId('chat-message')).toHaveCount(2)
      await expect(page.getByTestId('chat-subagents-error')).toContainText('the request is not open')
      await expect(req.getByRole('textbox')).toHaveValue('Too late')
    })
  })
}
