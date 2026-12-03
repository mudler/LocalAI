import { test, expect } from './coverage-fixtures.js'
import { installAgents, TRIGGERS } from './agents-fixtures.js'
import { DESTINATIONS, ROOM_TRIGGER, WORKFLOW, installWorkflows } from './workflows-fixtures.js'

// The editor of an automation: every automation opens in the graph, a
// one-step automation saves to its trigger, adding steps makes it a
// workflow, and the runs show live on the graph and as a table.

const HOOK = {
  id: 't5', name: 'Bookings from the site', prompt: 'Tell me who booked.', kind: 'event', source: 'webhook', hook_path: '/api/chats/hooks/abc123',
  enabled: true, agent_id: 'a1', fields: [{ path: 'title', type: 'text', required: true }], conditions: [],
}

async function install(page, { workflows, approvals, checkProblems } = {}) {
  const s = await installAgents(page, { triggers: [...TRIGGERS, ROOM_TRIGGER, HOOK], destinations: DESTINATIONS })
  await installWorkflows(page, s, { ...(workflows ? { workflows } : {}), approvals, checkProblems })
  return s
}

const call = (s, method, url) => s.calls.filter(c => c.method === method && c.url === url).pop()

test.describe('Automation editor', () => {
  test('the list opens every automation in the editor, with plain words beside the switch', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations')
    await expect(page.getByTestId('new-watch')).toHaveCount(0)
    const row = page.locator('[data-task="Morning digest"]')
    await expect(row.getByTestId('au-onoff')).toContainText('On')
    await expect(page.locator('[data-task="New contracts"]').getByTestId('au-onoff')).toContainText('Off')
    await expect(page.locator('[data-task="Room briefs"]')).toContainText('Several steps')
    await row.getByRole('link', { name: 'Morning digest' }).click()
    await expect(page).toHaveURL(/\/app\/automations\/t1$/)
    await expect(page.getByTestId('au-canvas')).toBeVisible()
    await expect(page.getByTestId('au-node-start')).toBeVisible()
    await expect(page.getByTestId('au-node-do')).toContainText('research-assistant')
  })

  test('the old trigger pages open the editor', async ({ page }) => {
    await install(page)
    await page.goto('/app/triggers/t1/edit')
    await expect(page).toHaveURL(/\/app\/automations\/t1$/)
    await page.goto('/app/triggers/new')
    await expect(page).toHaveURL(/\/app\/automations\/new$/)
  })

  test('a one-step automation edits its prompt in the graph and saves to its trigger', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-node-do').click()
    await page.getByTestId('au-instructions').fill('Summarise yesterday in three lines.')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const put = call(s, 'PUT', '/api/chats/triggers/t1')
    expect(put.body.prompt).toBe('Summarise yesterday in three lines.')
    expect(put.body.agent_id).toBe('a1')
    expect(s.calls.some(c => c.url === '/api/chats/workflows' && c.method === 'POST')).toBe(false)
  })

  test('the form view edits the same automation', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-view-form').click()
    await expect(page).toHaveURL(/view=form/)
    await expect(page.getByTestId('au-formview')).toBeVisible()
    await page.getByTestId('au-instructions').fill('Only the headlines.')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(call(s, 'PUT', '/api/chats/triggers/t1').body.prompt).toBe('Only the headlines.')
  })

  test('adding a step makes the automation a workflow of its trigger, on when it has no problems', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t5')
    await page.getByTestId('au-node-do').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-inbox').click()
    await expect(page.getByTestId('au-becomes-workflow')).toBeVisible()
    await page.getByTestId('au-inbox-title').fill('Booked: {title}')
    await page.getByTestId('au-use-title').selectOption({ label: 'title' })
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const made = call(s, 'POST', '/api/chats/workflows').body
    expect(made.trigger_id).toBe('t5')
    expect(made.steps.map(x => x.kind)).toEqual(['start', 'agent', 'inbox'])
    expect(made.links).toContainEqual({ from: 'do', to: 'inbox1' })
    expect(made.links).toContainEqual({ from: 'start', field: 'title', to: 'inbox1', input: 'title' })
    expect(s.calls.some(c => /\/api\/chats\/workflows\/w\d+\/enable$/.test(c.url)), 'the create turns it on in one call').toBe(false)
    await expect(page.getByTestId('au-skipping')).toHaveCount(0)
  })

  test('a live automation with a step that has a problem stays as it was, and says why', async ({ page }) => {
    const s = await install(page, { checkProblems: [{ step: 'inbox1', code: 'inbox.no_title', message: 'the Inbox row needs a title' }] })
    await page.goto('/app/automations/t5')
    await page.getByTestId('au-node-do').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-inbox').click()
    await expect(page.getByTestId('au-becomes-workflow')).toBeVisible()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/workflows/check')).toBe(true)
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-problem')).toBeVisible()
    expect(s.calls.some(c => c.method === 'POST' && c.url === '/api/chats/workflows')).toBe(false)
    expect(s.calls.some(c => c.method === 'PUT' && c.url === '/api/chats/triggers/t5')).toBe(false)
  })

  test('a workflow saves its steps with its version, and a step tests by itself', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await expect(page.getByTestId('au-node-send1')).toBeVisible()
    await page.getByTestId('au-node-send1').click()
    await expect(page.getByTestId('au-send-to')).toHaveValue(JSON.stringify(['k1', 'C1']))
    await page.getByTestId('au-send-text').fill('New brief: {answer}')
    await page.getByTestId('au-test-step-run').click()
    await expect(page.getByTestId('au-test-result')).toContainText('A test brief.')
    const put = call(s, 'PUT', '/api/chats/workflows/w1').body
    expect(put.version).toBe(3)
    expect(put.steps.find(x => x.id === 'send1').config.text).toBe('New brief: {answer}')
    expect(put.acts).toContain('act.send')
    expect(call(s, 'POST', '/api/chats/workflows/w1/steps/send1/test')).toBeTruthy()
  })

  test('an agent that may send itself warns when outside text can reach it', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-agent1').click()
    await page.getByTestId('au-agent-send').getByRole('checkbox').check()
    await expect(page.getByTestId('au-outside-warning')).toContainText('A Send message step is safer')
  })

  test('a step that changes things runs without asking unless its approval is turned on, and warns about outside text', async ({ page }) => {
    // The server check says which steps can send or delete; the mock says it of the new add-on step.
    const s = await install(page, { approvals: { addon1: { approval: 'none', risky: true } } })
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-agent1').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-addon').click()
    await page.getByTestId('au-tool-pick').selectOption({ label: 'tag_contact' })
    await expect(page.getByTestId('au-ask-on')).not.toBeChecked()
    await expect(page.getByTestId('au-ask-off')).toContainText('runs without asking anyone')
    await expect(page.getByTestId('au-ask-outside')).toContainText('Add a Filter step before it')
    await expect(page.getByTestId('au-approval-addon1')).toHaveCount(0)
    await expect(page.getByTestId('au-editor-save')).toBeEnabled()

    await page.getByTestId('au-ask-on').check()
    await expect(page.getByTestId('au-ask-outside')).toHaveCount(0)
    await expect(page.getByTestId('au-approval-addon1')).toHaveAttribute('data-state', 'asks')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(call(s, 'PUT', '/api/chats/workflows/w1').body.steps.find((x) => x.id === 'addon1').ask).toMatchObject({ who: ['owner'] })
  })

  test('approvals that are off show on the list, the automation and the step that would ask', async ({ page }) => {
    const skipped = { approval: 'skipped', risky: true }
    const wf = { ...WORKFLOW, steps: WORKFLOW.steps.map((st) => (st.id === 'send1' ? { ...st, ask: { who: ['owner'], wait_seconds: 14400 }, ...skipped } : st)) }
    await install(page, { workflows: [wf], approvals: { send1: skipped } })
    await page.goto('/app/automations')
    await expect(page.locator('[data-task="Room briefs"]').getByTestId('au-approvals-skipped')).toHaveText('Runs without asking')
    await expect(page.locator('[data-task="Morning digest"]').getByTestId('au-approvals-skipped')).toHaveCount(0)
    await page.goto('/app/automations/t3')
    await expect(page.getByTestId('au-approval-send1')).toHaveAttribute('data-state', 'skipped')
    await expect(page.getByTestId('au-approvals-off')).toContainText('1 step runs without asking anyone')
    await page.getByTestId('au-node-send1').click()
    await expect(page.getByTestId('au-ask-skipped')).toContainText('this step runs without asking anyone')
  })

  test('the start of a watch with steps says the reminders stay, and may also run when only the time moves', async ({ page }) => {
    const s = await installAgents(page, { triggers: [...TRIGGERS, { ...ROOM_TRIGGER, watch: { offset_minutes: -15, types: ['rooms.booking.created'] } }, HOOK], destinations: DESTINATIONS })
    await installWorkflows(page, s)
    await page.route(/\/api\/chats\/triggers\/t3\/reminders(\?.*)?$/, (route) => route.fulfill({ json: { reminders: [] } }))
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-start').click()
    const box = page.getByTestId('au-start-watch')
    await expect(box).toContainText('keep working as before')
    await expect(box).toContainText('instead of a chat')
    await page.getByTestId('au-start-moved').check()
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(call(s, 'PUT', '/api/chats/workflows/w1').body.steps.find((x) => x.kind === 'start').config).toEqual({ moved: true })
  })

  test('the start of an automation that is no watch has no notice about reminders', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-start').click()
    await expect(page.getByTestId('au-start-watch')).toHaveCount(0)
  })

  test('a workflow is put in a project from the editor, and keeps it when it saves', async ({ page }) => {
    const s = await install(page)
    await page.route(/\/api\/chats\/projects(\?.*)?$/, (route) => route.fulfill({ json: { projects: [{ id: 'p1', name: 'Client site redesign', status: 'active' }] } }))
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-project').selectOption({ label: 'Client site redesign' })
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(call(s, 'PUT', '/api/chats/workflows/w1').body.project_id).toBe('p1')
  })

  test('an argument of an add-on tool is set in the step, and the input it replaces goes from the graph', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-agent1').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-addon').click()
    await page.getByTestId('au-tool-pick').selectOption({ label: 'tag_contact' })
    const node = page.locator('[data-testid^="au-node-addon"]')
    await expect(node).toContainText('tag')
    await page.getByTestId('au-args').getByLabel(/^tag/).fill('vip')
    await expect(node).not.toContainText('tag text')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const put = call(s, 'PUT', '/api/chats/workflows/w1').body
    expect(put.steps.find(x => x.kind === 'addon').config).toEqual({ addon: 'crm', tool: 'tag_contact', args: { tag: 'vip' } })
  })

  test('the zoom of the canvas stays readable and the limits read in plain words', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/t3')
    const level = page.getByTestId('au-zoom').locator('.au-zoom__level')
    await expect(level).toHaveText(/%$/)
    expect(parseInt(await level.textContent(), 10)).toBeGreaterThanOrEqual(85)
    await expect(page.getByTestId('au-run-timeout').locator('option').first()).toHaveText('Default (1 hour)')
    await page.getByTestId('au-run-timeout').selectOption({ label: '2 hours' })
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
  })

  test('paths take the fields their conditions read', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-start').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-paths').click()
    const panel = page.getByTestId('au-paths')
    await panel.getByTestId('au-add-condition').click()
    await panel.getByLabel('Field').fill('guests')
    await panel.getByLabel('Operator').selectOption('gt')
    await panel.getByLabel('Value').fill('4')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const put = call(s, 'PUT', '/api/chats/workflows/w1').body
    const p = put.steps.find(x => x.kind === 'paths')
    expect(p.config.paths[0].when).toEqual([{ path: 'guests', type: 'number', op: 'gt', value: '4' }])
    expect(put.links).toContainEqual({ from: 'start', field: 'guests', to: p.id, input: 'guests' })
  })

  test('a Filter step goes on only for the runs its conditions take, with a pattern on a field', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-start').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-filter').click()
    const panel = page.getByTestId('au-filter')
    await panel.getByTestId('au-add-condition').click()
    await panel.getByLabel('Field').fill('title')
    await panel.getByLabel('Operator').selectOption('matches')
    await panel.getByLabel('Pattern').fill('^Stand')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const put = call(s, 'PUT', '/api/chats/workflows/w1').body
    const f = put.steps.find(x => x.kind === 'filter')
    expect(f.config.when).toEqual([{ path: 'title', type: 'text', op: 'matches', value: '^Stand' }])
    expect(put.links).toContainEqual({ from: 'start', field: 'title', to: f.id, input: 'title' })
  })

  test('a field that no step declares is used by its path', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-node-agent1').click()
    await page.getByTestId('au-add-step').click()
    await page.getByTestId('au-add-inbox').click()
    await page.getByTestId('au-inbox-title').fill('Brief: {summary}')
    // Each step of the list has its own "Another field…": the agent's is the last.
    const pick = page.getByTestId('au-use-summary')
    const other = await pick.locator('option', { hasText: 'Another field…' }).last().getAttribute('value')
    await pick.selectOption(other)
    await page.getByTestId('au-path-summary').fill('answer.summary')
    await page.getByTestId('au-path-use-summary').click()
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    const put = call(s, 'PUT', '/api/chats/workflows/w1').body
    const inbox = put.steps.find((x) => x.kind === 'inbox')
    expect(put.links).toContainEqual({ from: 'agent1', field: 'answer.summary', to: inbox.id, input: 'summary' })
  })

  test('turning on a workflow with problems lists them', async ({ page }) => {
    // The server's check of the graph finds the same problem as the stored
    // workflow: it replaces the stored problems once it answers.
    const problems = [{ step: 'send1', code: 'send.no_connection', message: 'no connection', fatal: true }]
    await install(page, { workflows: [{ ...WORKFLOW, enabled: false, problems }], checkProblems: problems })
    await page.goto('/app/automations/t3')
    await expect(page.getByTestId('au-skipping')).toBeVisible()
    await expect(page.getByTestId('au-node-state-send1')).toContainText('1 problem')
    await page.getByTestId('au-editor-switch').click()
    await expect(page.getByTestId('au-editor-problem')).toContainText('Fix the problems first')
    await expect(page.getByTestId('au-problems')).toContainText('has no channel to send to')
  })

  test('the runs show the failed step on the graph and in a table', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/t3?tab=runs')
    await expect(page.getByTestId('au-node-state-send1')).toHaveText('Failed')
    await expect(page.getByTestId('au-node-state-agent1')).toHaveText('Done')
    await page.getByTestId('au-node-send1').click()
    await expect(page.getByTestId('au-run-step')).toContainText('the message could not be sent')
    await page.getByTestId('au-runs-view-table').click()
    await expect(page.getByTestId('au-runs-table')).toContainText('the message could not be sent')
    await page.getByTestId('au-run-item').nth(1).click()
    await expect(page.getByTestId('au-runs-table')).not.toContainText('could not be sent')
  })

  test('a test run of a workflow opens its live run', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/t3')
    await page.getByTestId('au-test-run').click()
    await expect(page).toHaveURL(/tab=runs.*run=wr9|run=wr9.*tab=runs/)
    expect(call(s, 'POST', '/api/chats/workflows/w1/run')).toBeTruthy()
  })

  test('the wizard can start a workflow and opens it in the graph', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-schedule').click()
    await page.getByTestId('au-choice-flow').click()
    await expect(page.getByTestId('au-flow-note')).toBeVisible()
    await page.getByLabel('First step: an agent (optional)').selectOption('a1')
    await page.getByTestId('au-save').click()
    await expect(page).toHaveURL(/\/app\/automations\/t\d+\?view=graph$/)
    const made = call(s, 'POST', '/api/chats/workflows').body
    expect(made.steps.map(x => x.kind)).toEqual(['start', 'agent'])
    expect(made.trigger_id).toMatch(/^t\d+$/)
  })

  test('the advanced settings of the wizard are grouped with plain names', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-advanced').locator('summary').click()
    for (const id of ['au-group-limits', 'au-group-acts', 'au-group-answer', 'au-group-files']) await expect(page.getByTestId(id)).toBeVisible()
    await expect(page.getByTestId('au-group-acts')).toContainText('What it may do on its own')
  })
})
