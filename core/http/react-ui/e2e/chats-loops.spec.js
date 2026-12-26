import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The loops of a chat, with the API stubbed by a small model of the server:
// the tray above the message box, with a row for each loop and wait and its
// Pause, Resume and Stop, the row that asks before the first loop of a chat
// runs, the history line of what is over, and the messages that a loop or a
// wait sent. The server side
// (firing, limits, the yes stored with the chat) is tested in Go.

const AT = '2026-10-31T09:00:00Z'
const SHOTS = process.env.LOOP_SHOTS || ''

const HISTORY = [
  { seq: 1, turn: 1, role: 'user', text: 'Keep an eye on the build.', at: AT },
  { seq: 2, turn: 1, role: 'assistant', text: 'Sure, I will check it every few minutes.', at: AT },
  { seq: 3, turn: 2, role: 'user', text: 'Check the build and tell me when it is green.', loop: { id: 'l1', run: 4 }, at: AT },
  { seq: 4, turn: 2, role: 'assistant', text: 'Still red: two tests fail in the store package.', at: AT },
]

const loop = (extra = {}) => ({
  id: 'l1', prompt: 'Check the build and tell me when it is green.', interval: '5m', interval_seconds: 300,
  state: 'active', runs: 4, running: false, next: '2026-10-31T09:20:00Z', created: AT, ...extra,
})

// The server, in memory: the loops of chat c1 and the calls the page made.
async function serve(page, { loops = [loop()], agents = [], history = HISTORY } = {}) {
  const s = { loops: loops.map(l => ({ ...l })), calls: [], started: [] }
  await page.route(/\/api\/chats\/c1\/agents(\?.*)?$/, route => route.fulfill({ json: { sub_agents: agents, running: agents.filter(a => a.running).length, background_limit: 4 } }))
  await mockChat(page)
  const detail = () => ({
    id: 'c1', title: 'Build watch', model: 'qwen3-8b', kind: 'chat', created: AT, updated: AT, running: false, last_turn: 'done',
    pending: [], loops: s.loops,
  })
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: history } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail() }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...detail(), pending: undefined, loops: undefined }], persistent: true, files: true } }))
  await page.route('**/api/chats/agents*', route => route.fulfill({ json: { agents: [] } }))
  await page.route(/\/api\/chats\/skills(\?.*)?$/, route => route.fulfill({ json: { skills: [
    { id: 'personal:review', name: 'review', description: 'Check a change before it ships', layer: 'personal', path: '/s/review', enabled: true },
  ] } }))
  await page.route(/\/api\/chats\/c1\/loops(\/[a-z0-9]+)?$/, (route) => {
    const req = route.request()
    const id = new URL(req.url()).pathname.split('/').pop()
    s.calls.push(`${req.method()} ${id === 'loops' ? '' : id}`.trim())
    if (req.method() === 'GET') return route.fulfill({ json: { loops: s.loops } })
    if (req.method() === 'DELETE') {
      const n = s.loops.length
      s.loops = id === 'loops' ? [] : s.loops.filter(l => l.id !== id)
      return route.fulfill({ json: id === 'loops' ? { stopped: n } : { stopped: true } })
    }
    if (req.method() === 'PUT') {
      const { state } = req.postDataJSON()
      s.loops = s.loops.map(l => (l.id === id ? { ...l, state, next: state === 'active' ? AT : undefined } : l))
      return route.fulfill({ json: s.loops.find(l => l.id === id) })
    }
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      s.started.push(body)
      if (body.prompt.startsWith('/goal')) {
        return route.fulfill({ status: 400, json: { error: { message: 'a loop repeats plain text or a skill (/skill-name and its words); other commands cannot repeat: /goal is not a skill of this chat' } } })
      }
      const created = loop({ id: `n${s.loops.length + 1}abcdef`, prompt: body.prompt, interval: body.interval || '', interval_seconds: body.interval ? 300 : 0, state: s.loops.length ? 'active' : 'pending', runs: 0, next: undefined })
      s.loops = [...s.loops, created]
      return route.fulfill({ status: 201, json: created })
    }
    return route.fallback()
  })
  return s
}

async function open(page, opts) {
  const s = await serve(page, opts)
  await page.goto('/app/chats/c1')
  await expect(page.getByTestId('chat-message').nth(3)).toBeVisible()
  return s
}

// The actions of a row. On a phone they are with the details, so it opens first.
async function act(row, id) {
  const button = row.getByTestId(id)
  if (await button.count() === 0) await row.getByTestId('tray-row-toggle').click()
  await button.click()
}

async function shot(page, name) {
  if (!SHOTS) return
  await page.getByTestId('chat-composer').scrollIntoViewIfNeeded()
  await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

for (const [name, size] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]]) {
  test.describe(name, () => {
    test.use({ viewport: size })

    test('the first loop of a chat asks before it runs; Start confirms it', async ({ page }) => {
      const s = await open(page, { loops: [loop({ state: 'pending', runs: 0, next: undefined })] })
      const card = page.getByTestId('loop-confirm')
      await expect(card).toContainText('Run this every 5 minutes until you stop it?')
      await expect(card).toContainText('Check the build')
      await expect(page.getByTestId('loop-row')).toHaveCount(0)
      await shot(page, `${name}-confirm`)
      await card.getByTestId('loop-confirm-start').click()
      await expect(card).toHaveCount(0)
      await expect(page.getByTestId('loop-row')).toHaveAttribute('data-state', 'active')
      expect(s.calls).toContain('PUT l1')
    })

    test('Cancel removes a loop that waits for a yes', async ({ page }) => {
      const s = await open(page, { loops: [loop({ state: 'pending', runs: 0, interval: '', interval_seconds: 0 })] })
      await expect(page.getByTestId('loop-confirm')).toContainText('each time the model asks')
      await page.getByTestId('loop-confirm-cancel').click()
      await expect(page.getByTestId('loop-bar')).toHaveCount(0)
      expect(s.calls).toContain('DELETE l1')
    })

    test('a running loop shows its pace and run, and pauses, resumes and stops', async ({ page }) => {
      const s = await open(page)
      const row = page.getByTestId('loop-row')
      await expect(row.getByTestId('tray-title')).toHaveText('Check the build and tell me when it is green.')
      await expect(row.getByTestId('tray-meta')).toHaveText(/^every 5 min · run 4 · next at /)
      await shot(page, `${name}-row`)
      await act(row, 'loop-pause')
      await expect(row).toHaveAttribute('data-state', 'paused')
      await expect(row.getByTestId('tray-meta')).toHaveText('every 5 min · paused')
      await act(row, 'loop-resume')
      await expect(row).toHaveAttribute('data-state', 'active')
      await act(row, 'loop-stop')
      await expect(page.getByTestId('loop-bar')).toHaveCount(0)
      expect(s.calls).toEqual(expect.arrayContaining(['PUT l1', 'DELETE l1']))
    })

    test('a loop that reports to a messaging app says where and when, and one that does not says nothing', async ({ page }) => {
      await open(page, { loops: [
        loop({ id: 'l4', report: { connection: 'conn1', connection_name: 'Team chat', channel: 'G1', channel_label: 'General', mode: 'on_done' } }),
        // The names are gone: the ids stand in, so the destination is still shown.
        loop({ id: 'l5', report: { connection: 'conn1', channel: 'G3', mode: 'on_problem' } }),
      ] })
      const rows = page.getByTestId('loop-row')
      await expect(rows).toHaveCount(2)
      for (const [i, text] of ['Reports when done: General · Team chat', 'Reports on a problem: G3 · conn1'].entries()) {
        await rows.nth(i).getByTestId('tray-row-toggle').click()
        await expect(rows.nth(i).getByTestId('fact-report')).toHaveText(text)
      }
    })

    test('a loop that failed comes first and says why; one that ended folds into the history', async ({ page }) => {
      const s = await open(page, { loops: [
        loop(),
        loop({ id: 'l2', state: 'ended', next: undefined, interval: '', interval_seconds: 0, reason: 'Done: the build is green' }),
        loop({ id: 'l3', state: 'paused', runs: 3, failures: 3, next: undefined, reason: 'Paused after 3 failed runs in a row.' }),
      ] })
      const rows = page.getByTestId('loop-row')
      await expect(rows).toHaveCount(2)
      await expect(rows.nth(0)).toHaveAttribute('data-tone', 'error')
      await expect(rows.nth(0).getByTestId('tray-meta')).toContainText('Paused after 3 failed runs in a row.')
      await expect(page.getByTestId('tray-note')).toHaveText('2 tasks · 1 to look at')
      await page.getByTestId('tray-history-toggle').click()
      await expect(page.getByTestId('tray-past')).toContainText('Done: the build is green')
      await page.getByTestId('tray-past-dismiss').click()
      await expect(page.getByTestId('tray-history')).toHaveCount(0)
      expect(s.calls).toContain('DELETE l2')
    })

    test('a message that a loop sent carries a label, one you typed does not', async ({ page }) => {
      await open(page)
      const users = page.locator('[data-testid="chat-message"][data-role="user"]')
      await expect(users.nth(1).getByTestId('message-loop-label')).toHaveText('Loop run 4')
      await expect(users.nth(0).getByTestId('message-loop-label')).toHaveCount(0)
      await users.nth(1).scrollIntoViewIfNeeded()
      if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}-label.png` })
    })
  })
}

test.describe('the /loop command', () => {
  test.use({ viewport: { width: 1440, height: 900 } })
  const box = (page) => page.getByTestId('chat-input')

  test('starts a loop with an interval; the first asks for a yes', async ({ page }) => {
    const s = await open(page, { loops: [] })
    await box(page).fill('/lo')
    await expect(page.getByTestId('home-slash-loop')).toBeVisible()
    await box(page).press('Tab')
    await expect(box(page)).toHaveValue('/loop ')
    await expect(page.getByTestId('home-slash-arg-loop-list')).toBeVisible()
    await expect(page.getByTestId('home-slash-arg-loop-stop')).toHaveCount(0)
    await box(page).pressSequentially('5m Check the build.')
    await box(page).press('Enter')
    await expect.poll(() => s.started).toEqual([{ interval: '5m', prompt: 'Check the build.' }])
    await expect(box(page)).toHaveValue('')
    await expect(page.getByTestId('loop-confirm')).toContainText('Run this every 5 minutes until you stop it?')
    await shot(page, 'slash-started')
  })

  test('a self-paced loop and a skill prompt', async ({ page }) => {
    const s = await open(page)
    await box(page).fill('/loop /skill review the diff')
    await box(page).press('Enter')
    await expect.poll(() => s.started).toEqual([{ prompt: '/review the diff' }])
    await expect(page.getByTestId('loop-row')).toHaveCount(2)
  })

  test('a command that is not a skill is refused with the reason', async ({ page }) => {
    await open(page)
    await box(page).fill('/loop 5m /goal finish it')
    await box(page).press('Enter')
    await expect(page.getByRole('alert')).toContainText('other commands cannot repeat')
    await expect(box(page)).toHaveValue('/loop 5m /goal finish it')
  })

  test('/loop list shows the loops; /loop stop completes from them', async ({ page }) => {
    const s = await open(page, { loops: [loop(), loop({ id: 'aa0000bb', prompt: 'Watch the queue.', interval: '', interval_seconds: 0, runs: 2 })] })
    await box(page).fill('/loop list')
    await box(page).press('Enter')
    const list = page.getByTestId('loop-list')
    await expect(list.getByTestId('loop-list-row')).toHaveCount(2)
    await expect(list.getByTestId('loop-list-row').nth(0)).toContainText('l1')
    await expect(list.getByTestId('loop-list-row').nth(1)).toContainText('self-paced · active · run 2')
    await shot(page, 'slash-list')
    await list.getByTestId('loop-list-close').click()
    await expect(list).toHaveCount(0)

    await box(page).fill('/loop stop ')
    await expect(page.getByTestId('home-slash-arg-loop-stop-all')).toBeVisible()
    await expect(page.getByTestId('home-slash-arg-loop-stop-aa0000bb')).toContainText('Watch the queue.')
    await shot(page, 'slash-stop-menu')
    await page.getByTestId('home-slash-arg-loop-stop-aa0000bb').click()
    await expect(page.getByTestId('loop-row')).toHaveCount(1)
    expect(s.calls).toContain('DELETE aa0000bb')

    await box(page).fill('/loop stop zz')
    await box(page).press('Enter')
    await expect(page.getByRole('alert')).toContainText('No loop of this chat matches zz')
    await box(page).fill('/loop stop ')
    await box(page).press('Enter')
    await expect(page.getByTestId('loop-bar')).toHaveCount(0)
    expect(s.calls).toContain('DELETE l1')
  })
})

// Waits: a loop whose check is code. The server sends kind "wait" and a watch
// object; the row says what it waits for, how the checks go and how it ends.
// The cases build it at run time: times are relative to now, so "last 20 s ago" and "next check in 40 s" hold.
const secs = n => new Date(Date.now() + n * 1000).toISOString()
const REASON = 'The model download has to finish before the benchmark can start.'
const wait = (watch = {}, extra = {}) => loop({
  id: 'w1', prompt: 'Wait for the model download to finish', interval: '1m', interval_seconds: 60, runs: 0, kind: 'wait',
  next: secs(40),
  watch: {
    phase: 'waiting', reason: REASON, source_kind: 'tool', source: 'list_downloads',
    mode: 'change', condition: 'the output changes', checks: 4, last_check: secs(-20), outcome: 'unchanged',
    next_check: secs(40), deadline: secs(3540), errors: 0, max_errors: 3, ...watch,
  },
  ...extra,
})
const ended = (end, watch = {}, extra = {}) => wait({ phase: 'ended', end, next_check: undefined, ...watch }, { state: 'ended', next: undefined, ...extra })

const WAIT_CASES = [
  ['waiting', () => wait(), 'run', /^Checked 4 times · next check in \d+ s$/],
  ['counted', () => wait({ outcome: 'not_yet', matched: 1, total: 3 }), 'run', /^1 of 3 done · next check in \d+ s$/],
  ['waking', () => wait({ phase: 'waking', end: 'condition_met', outcome: 'changed', next_check: undefined }), 'ok', 'The condition was met. Asking the model what to do.'],
  ['error-streak', () => wait({ errors: 2, outcome: 'error', last_error: 'status.example.com/api/job: 503' }), 'warn', /^Last check failed \(2 of 3 in a row\) · next check/],
  ['timed-out', () => ended('timed_out', { checks: 60 }), 'warn', /^Timed out, the condition was not met · /],
  ['condition-met', () => ended('condition_met', { checks: 7, outcome: 'changed' }), 'ok', /^Done: the condition was met · /],
  ['source-failed', () => ended('source_failing', { errors: 3, outcome: 'error', last_error: 'status.example.com/api/job: connection refused' }), 'error', /^Stopped: the source failed 3 times in a row · /],
  ['paused', () => wait({ phase: 'paused', next_check: undefined }, { state: 'paused', next: undefined }), 'warn', 'Wait paused'],
]

for (const [name, size] of [['desktop', { width: 1440, height: 900 }], ['phone', { width: 390, height: 844 }]]) {
  test.describe(`waits, ${name}`, () => {
    test.use({ viewport: size })

    for (const [slug, w, tone, meta] of WAIT_CASES) {
      test(`a wait shows as ${slug}`, async ({ page }) => {
        await open(page, { loops: [w()] })
        const row = page.getByTestId('wait-row')
        await expect(row).toHaveCount(1)
        await expect(page.getByTestId('loop-row')).toHaveCount(0)
        await expect(row).toHaveAttribute('data-tone', tone)
        await expect(row.getByTestId('tray-title')).toHaveText(REASON)
        await expect(row.getByTestId('tray-meta')).toHaveText(meta)
        // The name of the tool is a detail.
        await expect(row).not.toContainText('list_downloads')
        await row.getByTestId('tray-row-toggle').click()
        await expect(row.getByTestId('fact-source')).toHaveText('Watching tool list_downloads · every 1 min')
        await expect(row.getByTestId('fact-until')).toHaveText('Until the output changes')
        await shot(page, `${name}-wait-${slug}`)
      })
    }

    test('the details of a wait name the deadline and the last error, and Stop removes it', async ({ page }) => {
      const s = await open(page, { loops: [wait({ errors: 2, outcome: 'error', last_error: 'status.example.com/api/job: 503' })] })
      const row = page.getByTestId('wait-row')
      await row.getByTestId('tray-row-toggle').click()
      await expect(row.getByTestId('fact-deadline')).toHaveText(/^Gives up at .+ \(in (58|59) min\)$/)
      await expect(row.getByTestId('fact-error')).toHaveText('Last check failed (2 of 3 in a row): status.example.com/api/job: 503')
      await act(row, 'wait-stop')
      await expect(page.getByTestId('loop-bar')).toHaveCount(0)
      expect(s.calls).toContain('DELETE w1')
    })

    test('an ended wait can be dismissed, and a paused one resumed', async ({ page }) => {
      const s = await open(page, { loops: [ended('timed_out', {}, { id: 'w2' }), WAIT_CASES.at(-1)[1]()] })
      const over = page.locator('[data-testid="wait-row"][data-end="timed_out"]')
      await act(over, 'wait-dismiss')
      await expect(over).toHaveCount(0)
      await act(page.getByTestId('wait-row'), 'wait-resume')
      await expect(page.getByTestId('wait-row')).toHaveAttribute('data-state', 'active')
      expect(s.calls).toEqual(expect.arrayContaining(['DELETE w2', 'PUT w1']))
    })

    test('a wait armed again is one row, and its earlier checks are one line', async ({ page }) => {
      await open(page, { loops: [wait({ earlier: [{ at: secs(-900), checks: 2, end: 'condition_met' }, { at: secs(-300), checks: 4, end: 'condition_met' }], earlier_checks: 6 })] })
      await expect(page.getByTestId('wait-row')).toHaveCount(1)
      const line = page.getByTestId('tray-history-toggle')
      await expect(line).toHaveText('6 earlier checks')
      await expect(line).toHaveAttribute('aria-expanded', 'false')
      await line.click()
      await expect(page.getByTestId('tray-past')).toHaveCount(2)
      await expect(page.getByTestId('tray-past').first()).toContainText('Checked 4 times · condition met')
      await expect(page.getByTestId('tray-past-dismiss')).toHaveCount(0)
      await shot(page, `${name}-wait-again`)
    })

    test('waits that ended fold into the history; Clear all removes them', async ({ page }) => {
      const s = await open(page, { loops: [ended('condition_met', {}, { id: 'e1' }), ended('condition_met', {}, { id: 'e2' }), wait()] })
      await expect(page.getByTestId('wait-row')).toHaveCount(1)
      await expect(page.getByTestId('tray-history-toggle')).toHaveText('2 finished')
      await page.getByTestId('tray-history-toggle').click()
      await page.getByTestId('tray-history-clear').click()
      await expect(page.getByTestId('tray-history')).toHaveCount(0)
      expect(s.calls.filter(c => c.startsWith('DELETE')).sort()).toEqual(['DELETE e1', 'DELETE e2'])
    })

    test('a wait and a loop share the tray; /loop list names the wait', async ({ page }) => {
      await open(page, { loops: [loop(), wait()] })
      await expect(page.getByTestId('loop-row')).toHaveCount(1)
      await expect(page.getByTestId('wait-row')).toHaveCount(1)
      await page.getByTestId('chat-input').fill('/loop list')
      await page.getByTestId('chat-input').press('Enter')
      await expect(page.getByTestId('loop-list-row').nth(1)).toContainText('Wait · waiting · Next check in')
    })

    test('a chat with nothing armed shows no tray', async ({ page }) => {
      await open(page, { loops: [] })
      await expect(page.getByTestId('loop-bar')).toHaveCount(0)
    })

    test('Stop all waits ends the waits and leaves a loop alone', async ({ page }) => {
      const s = await open(page, { loops: [loop(), wait({}, { id: 'm0' }), wait({}, { id: 'm1' }), wait({}, { id: 'm2' })] })
      const toggle = page.getByTestId('tray-toggle')
      // Four rows are too many for a phone: there the tray starts closed.
      await expect(toggle).toHaveAttribute('aria-expanded', String(name === 'desktop'))
      await expect(page.getByTestId('tray-note')).toContainText('4 tasks')
      if (name === 'phone') await toggle.click()
      await expect(page.getByTestId('wait-row')).toHaveCount(3)
      await page.getByTestId('tray-stop-waits').click()
      await expect(page.getByTestId('wait-row')).toHaveCount(0)
      await expect(page.getByTestId('loop-row')).toHaveCount(1)
      expect(s.calls.filter(c => c.startsWith('DELETE')).sort()).toEqual(['DELETE m0', 'DELETE m1', 'DELETE m2'])
    })

    test('the wake-up of a wait is one quiet line that opens to the data', async ({ page }) => {
      const RAW = '[Wait ended: the condition was met (changed), after 2 checks.]\n-{"status":"downloading"}\n+{"status":"done"}'
      await open(page, { loops: [], history: [
        ...HISTORY.slice(0, 2),
        { seq: 3, turn: 2, role: 'user', text: RAW, loop: { id: 'w1', run: 1, wait: { end: 'condition_met', checks: 2, reason: REASON } }, at: AT },
        { seq: 4, turn: 2, role: 'assistant', text: 'The download is done.', at: AT },
        { seq: 5, turn: 3, role: 'user', text: '[Wait ended: it ran out. The condition was NOT met.]\nold', loop: { id: 'w0', run: 1 }, at: AT },
      ] })
      const lines = page.getByTestId('wake-line')
      await expect(lines).toHaveCount(2)
      await expect(lines.nth(0)).toContainText(`condition met · ${REASON}`)
      await expect(lines.nth(1)).toContainText('timed out')
      await expect(page.getByTestId('message-loop-label')).toHaveCount(0)
      await expect(lines.nth(0)).not.toContainText('downloading')
      await lines.nth(0).getByTestId('wake-toggle').click()
      await expect(lines.nth(0).getByTestId('wake-body')).toContainText('Checked 2 times')
      await lines.nth(0).getByTestId('wake-data-toggle').click()
      await expect(lines.nth(0).getByTestId('wake-data')).toContainText('"status":"done"')
    })

    test('a looping sub-agent shows as running with its wait line', async ({ page }) => {
      await open(page, { loops: [], agents: [
        { id: 's1', title: 'Download watcher', created: AT, updated: AT, running: true, last_turn: 'done', loop: wait() },
        { id: 's2', title: 'Release notes', created: AT, updated: AT, running: false, last_turn: 'done' },
      ] })
      await page.getByTestId('chat-subagents-button').click()
      const rows = page.getByTestId('chat-subagent')
      await expect(rows).toHaveCount(2)
      await expect(rows.nth(0)).toContainText('Running')
      await expect(rows.nth(0).getByTestId('chat-subagent-loop')).toHaveText(/^Waiting for: The model download has to finish before the benchmark can start\. · Next check in \d+ s$/)
      await expect(rows.nth(1).getByTestId('chat-subagent-loop')).toHaveCount(0)
    })

    test('a looping sub-agent without a wait shows its loop', async ({ page }) => {
      await open(page, { loops: [], agents: [
        { id: 's1', title: 'Queue watcher', created: AT, updated: AT, running: true, last_turn: 'done', loop: loop({ interval: '', interval_seconds: 0, runs: 3 }) },
      ] })
      await page.getByTestId('chat-subagents-button').click()
      await expect(page.getByTestId('chat-subagent-loop')).toHaveText('Looping · self-paced · run 3')
    })
  })
}
