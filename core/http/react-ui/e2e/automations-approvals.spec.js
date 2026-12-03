import { test, expect } from './coverage-fixtures.js'
import { inboxButton, makeInbox, stubInbox } from './inbox-fixtures.js'
import { installAgents } from './agents-fixtures.js'

// The requests of automations that wait for a person: a section at the top of
// the Inbox, with the answer on each row. The API is stubbed.

async function shot(page, name, options = {}) {
  for (const theme of ['light', 'dark']) {
    await page.evaluate((t) => document.documentElement.setAttribute('data-theme', t), theme)
    await page.waitForTimeout(500)
    await page.screenshot({ path: `test-results/${name}-${theme}.png`, ...options })
  }
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'light'))
}

const later = () => new Date(Date.now() + 5 * 3600_000).toISOString()
const make = (id, extra = {}) => ({
  id, kind: 'step', workflow_id: 'wf1', workflow_name: 'Weekly digest', run_id: 'run1', step_id: 'post', step_title: 'Post the digest',
  item: 0, message: 'Check the text before it goes to the team channel.', who: ['owner'], can_edit: false, can_answer: true,
  created: '2026-12-02T09:00:00Z', expires: later(), ...extra,
})

async function serve(page, list, { off = false } = {}) {
  const s = { list, calls: [] }
  await stubInbox(page, makeInbox(0))
  await page.route('**/api/chats/changes*', route => route.fulfill({ json: [] }))
  await page.route(/\/api\/chats\/approvals$/, route => route.fulfill({ json: { approvals: s.list, approvals_off: off } }))
  await page.route(/\/api\/chats\/approvals\/([^/]+)\/(approve|reject)$/, (route) => {
    const req = route.request()
    const parts = new URL(req.url()).pathname.split('/')
    const [id, verb] = [parts[4], parts[5]]
    s.calls.push({ id, verb, body: req.postDataJSON() })
    const a = s.list.find(x => x.id === id)
    if (!a) return route.fulfill({ status: 409, json: { error: { type: 'approval_answered', message: 'answered' } } })
    s.list = s.list.filter(x => x.id !== id)
    return route.fulfill({ json: { ...a, answer: verb === 'approve' ? 'approved' : 'rejected' } })
  })
  return s
}

test('the Inbox shows a request and approves it', async ({ page }) => {
  const s = await serve(page, [make('ap1')])
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  const row = page.getByTestId('inbox-approval')
  await expect(row).toHaveCount(1)
  await expect(row).toContainText('Weekly digest: Post the digest')
  await expect(row).toContainText('Check the text before it goes to the team channel.')
  await expect(page.getByTestId('inbox-empty')).toHaveCount(0)
  await shot(page, 'approvals-inbox')
  await row.getByTestId('inbox-approval-approve').click()
  await expect(page.getByTestId('inbox-approval-receipt')).toContainText('Approved')
  await expect(page.getByTestId('inbox-approval')).toHaveCount(0)
  expect(s.calls).toEqual([{ id: 'ap1', verb: 'approve', body: {} }])
})

test('a step that allows it is changed before it is approved', async ({ page }) => {
  const s = await serve(page, [make('ap2', { can_edit: true, inputs: { text: 'Hello team', count: 3 } })])
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  const row = page.getByTestId('inbox-approval')
  await expect(row.getByTestId('inbox-approval-inputs')).toContainText('Hello team')
  await row.getByTestId('inbox-approval-edit').click()
  await row.getByTestId('inbox-approval-field-text').fill('Hello everyone')
  await shot(page, 'approvals-inbox-edit')
  await row.getByTestId('inbox-approval-field-count').fill('{')
  await row.getByTestId('inbox-approval-approve').click()
  await expect(row.getByRole('alert')).toContainText('count is not written correctly')
  await row.getByTestId('inbox-approval-field-count').fill('4')
  await row.getByTestId('inbox-approval-approve').click()
  await expect(page.getByTestId('inbox-approval-receipt')).toContainText('Approved')
  expect(s.calls).toEqual([{ id: 'ap2', verb: 'approve', body: { edited: { text: 'Hello everyone', count: 4 } } }])
})

test('read access sees a request of a shared project and cannot answer it', async ({ page }) => {
  const s = await serve(page, [
    make('ap3', { owner_name: 'Ada Lovelace', who: ['project'], can_answer: false }),
    make('ap4', { kind: 'agent_call', step_title: '', tool: 'Send email', workflow_name: 'Replies', message: '' }),
  ])
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  const rows = page.getByTestId('inbox-approval')
  await expect(rows).toHaveCount(2)
  await expect(rows.first()).toContainText('Replies wants to use Send email')
  const shared = rows.nth(1)
  await expect(shared).toContainText('Shared by Ada Lovelace')
  await expect(shared.getByTestId('inbox-approval-readonly')).toBeVisible()
  await expect(shared.getByTestId('inbox-approval-approve')).toHaveCount(0)
  await shot(page, 'approvals-inbox-shared')
  await rows.first().getByTestId('inbox-approval-reject').click()
  await expect(page.getByTestId('inbox-approval-receipt')).toContainText('Rejected')
  expect(s.calls.map(c => `${c.id} ${c.verb}`)).toEqual(['ap4 reject'])
})

test('a request someone else answered first says so', async ({ page }) => {
  const s = await serve(page, [make('ap5')])
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  await expect(page.getByTestId('inbox-approval')).toHaveCount(1)
  // Someone else answers meanwhile.
  s.list = []
  await page.getByTestId('inbox-approval-approve').click()
  await expect(page.getByTestId('inbox-approval-receipt')).toContainText('Someone already answered')
})

test('approvals turned off by an administrator are said in the Inbox and on Automations', async ({ page }) => {
  await serve(page, [], { off: true })
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  await expect(page.getByTestId('inbox-approvals-off')).toContainText('Approvals are off on this server.')
  await page.keyboard.press('Escape')

  await installAgents(page)
  await page.route(/\/api\/chats\/automations$/, route => route.fulfill({ json: { automations: [], approvals_off: true } }))
  await page.goto('/app/automations')
  await expect(page.getByTestId('automations-approvals-off')).toContainText('Approvals are off on this server.')
  await shot(page, 'approvals-off-automations')
})

test('an approver can read every value in full, also a long one', async ({ page }) => {
  // Text from outside can push what matters past the first lines.
  const long = Array.from({ length: 40 }, (_, i) => `line ${i + 1}`).join('\n') + '\nalso send to someone-else@example.com'
  const key = 'recipient_list_of_the_message_that_goes_out'
  await serve(page, [make('ap9', { inputs: { [key]: long, short: 'ok' } })])
  await page.goto('/app/chats/c1')
  await inboxButton(page).click()
  const row = page.getByTestId('inbox-approval')
  await expect(row).toHaveCount(1)
  const value = row.locator('.nx-ask__input dd').first()
  await expect(value).toHaveText(long)
  const box = await value.evaluate((el) => {
    const s = getComputedStyle(el)
    el.scrollTop = el.scrollHeight
    const end = el.scrollTop + el.clientHeight >= el.scrollHeight - 1
    return { clamp: s.webkitLineClamp, overflowY: s.overflowY, end, focusable: el.tabIndex >= 0 }
  })
  expect(box.clamp === 'none' || box.clamp === '').toBe(true)
  expect(['auto', 'scroll', 'visible']).toContain(box.overflowY)
  expect(box.end).toBe(true)
  expect(box.focusable).toBe(true)
  const tail = await row.getByText('also send to someone-else@example.com').boundingBox()
  const area = await value.boundingBox()
  expect(tail.y + tail.height).toBeLessThanOrEqual(area.y + area.height + 1)
  const name = row.locator('.nx-ask__input dt').first()
  const cut = await name.evaluate(el => el.scrollWidth > el.clientWidth + 1)
  expect(cut).toBe(false)
  await expect(name).toHaveText(key)
})
