import { test, expect } from './coverage-fixtures.js'
import { mockPlanner, SUGGESTED } from './setup-panel-fixtures.js'

// "Set up <add-on> with an agent": the host's panel, its consent rules and its
// undo, and the roles and connections of Your setup.

const panel = (page) => page.getByTestId('addon-setup-panel')
const next = (page) => page.getByTestId('panel-next').click()
const pick = (page, id) => page.locator(`[data-testid="panel-agent"][data-agent="${id}"]`).click()
const writes = (state, route) => state.writes.filter(w => w.route === route)

async function openPanel(page, options) {
  const state = await mockPlanner(page, options)
  await page.goto('/app/addons/planner?tab=setup')
  await page.getByTestId('setup-with-agent').first().click()
  await expect(panel(page)).toBeVisible()
  return state
}

// Agent, changes, tools, reaching you: to the review, changing nothing else.
async function toReview(page, agent = 'ag1') {
  await pick(page, agent)
  await next(page)
  await next(page)
  await expect(page.getByTestId('tool-count')).toBeVisible()
  await next(page)
  await next(page)
  await expect(page.getByTestId('panel-apply')).toBeVisible()
}

test.describe('The setup panel', () => {
  test('applies only what the person ticked, and undoes it', async ({ page }) => {
    const state = await openPanel(page)
    // Nothing is chosen for the person, and a shared agent cannot be chosen.
    await expect(page.getByTestId('panel-next')).toBeDisabled()
    await expect(page.getByTestId('panel-shared-agent')).toContainText('Shared with you by carol')
    await pick(page, 'ag1')
    await next(page)

    const grant = page.getByTestId('panel-change-grant-act.addons')
    await expect(grant.getByRole('checkbox')).not.toBeChecked()
    await expect(grant).toContainText('Lets it do more without you')
    await expect(grant).toContainText('The add-on says: It adds tasks while you are away.')
    // The suggested text is shown as text, whole.
    await expect(page.getByTestId('panel-instructions-text')).toHaveText(SUGGESTED)
    await page.getByTestId('panel-instructions-toggle').click()
    await page.getByTestId('panel-instructions-edit').fill('  Read the beds first.  ')
    await page.getByTestId('panel-instructions-toggle').click()
    await next(page)

    await expect(page.getByTestId('delegation-tool-addon__planner__list_beds')).toBeChecked()
    await expect(page.getByTestId('delegation-tool-addon__planner__add_task')).not.toBeChecked()
    await page.getByRole('button', { name: 'Show the tools of Files' }).click()
    await expect(page.getByTestId('delegation-tool-search_files')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-private-search_files')).toContainText('An add-on never runs it by itself')
    await page.getByTestId('tool-tick-reads').click()
    await expect(page.getByTestId('delegation-tool-search_files')).not.toBeChecked()
    expect(state.previews[0]).toContain('withAddon=true')
    expect(state.previews[0]).toContain('withSkill=planting')
    await next(page)

    await expect(page.getByTestId('panel-inbox')).not.toBeChecked()
    await expect(page.getByTestId('panel-conversations')).not.toBeChecked()
    await expect(page.getByTestId('panel-tool-calls')).not.toBeChecked()
    await expect(page.getByTestId('panel-purpose-b1-questions')).not.toBeChecked()
    await page.getByTestId('panel-purpose-b1-questions').check()
    await page.getByTestId('panel-purpose-b2-results').check()
    await next(page)

    await expect(page.getByTestId('panel-review-who')).toContainText('Garden Planner will use your agent Gardener for Planner.')
    await expect(page.getByTestId('panel-review-text')).toHaveText('Read the beds first.')
    expect(state.writes).toEqual([])
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-done')).toContainText('Garden Planner now works with Gardener')

    const [setup] = writes(state, 'agent-setup')
    expect(setup.confirm).toBe('planner')
    expect(setup.body).toEqual({ agent: 'ag1', revision: 'r1', changes: [
      { op: 'addAddon', value: 'planner' },
      { op: 'addSkill', value: 'planting' },
      { op: 'appendInstructions', value: 'Read the beds first.' },
    ] })
    const [put] = writes(state, 'delegation')
    expect(put.confirm).toBe('planner')
    expect(put.body.delegatedAgents).toEqual([expect.objectContaining({ agent: 'ag1', roles: ['planner'], agentTools: ['addon__planner__list_beds', 'web_search'] })])
    expect(put.body.connections).toEqual([{ binding: 'b1', purposes: ['questions'] }, { binding: 'b2', purposes: ['results'] }])
    expect(put.body.toolCalls).toBeFalsy()
    expect(put.body.inbox).toBeFalsy()
    // Only a role that is still empty is offered.
    await expect(page.getByTestId('panel-role-more-checker')).toBeVisible()
    await expect(page.getByTestId('panel-role-more-planner')).toHaveCount(0)

    await page.getByTestId('panel-undo').click()
    await expect(page.getByTestId('panel-undone')).toContainText('Your earlier setup is back.')
    expect(writes(state, 'agent-setup')[1].body.changes.map(c => c.op)).toEqual(['removeAddon', 'removeSkill', 'removeInstructions'])
    expect(writes(state, 'delegation')[1].method).toBe('DELETE')
    await page.getByTestId('panel-close').click()
    await expect(panel(page)).toHaveCount(0)
  })

  test('keeps the choices when the agent changed, and says what changed', async ({ page }) => {
    let refused = false
    const state = await openPanel(page, { onSetup: (body, s) => {
      if (refused) return null
      refused = true
      s.agents.ag1.has.acts = ['act.send']
      s.agents.ag1.revision = 'r2'
      return { status: 409, error: { type: 'agent_changed', message: 'changed' } }
    } })
    await toReview(page)
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-problem')).toContainText('Nothing was applied')
    await expect(page.getByTestId('panel-difference')).toContainText('Send messages on its own')
    await expect(page.getByTestId('panel-change-addon').getByRole('checkbox')).toBeChecked()
    expect(writes(state, 'delegation')).toEqual([])
    await next(page)
    await next(page)
    await next(page)
    await expect(page.getByTestId('panel-review-acts')).toContainText('Send messages on its own')
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-done')).toBeVisible()
    expect(writes(state, 'agent-setup')[1].body.revision).toBe('r2')
  })

  test('says what was applied when the setup could not be saved, and undoes the agent', async ({ page }) => {
    const state = await openPanel(page, { onPut: () => ({ status: 500, error: { message: 'the store is busy' } }) })
    await toReview(page)
    await page.getByTestId('panel-apply').click()
    const partial = page.getByTestId('panel-partial')
    await expect(partial).toContainText('Gardener was changed, but what Garden Planner may do for you was not saved.')
    await expect(partial).toContainText('the store is busy')
    await expect(partial).toContainText('Add the skill planting')
    await page.getByTestId('panel-undo').click()
    await expect(page.getByTestId('panel-undone')).toContainText('The changes to Gardener were undone.')
    expect(writes(state, 'agent-setup')[1].body.changes.every(c => c.op.startsWith('remove') || c.op === 'revoke')).toBe(true)
  })

  test('warns that a run will stop, and allows it only when the person says so', async ({ page }) => {
    const state = await openPanel(page)
    await pick(page, 'ag1')
    await next(page)
    await next(page)
    await page.getByTestId('delegation-tool-addon__planner__add_task').check()
    await next(page)
    await next(page)
    await expect(page.getByTestId('panel-stops')).toBeVisible()
    await page.getByTestId('panel-allow').click()
    await expect(page.getByTestId('panel-stops')).toHaveCount(0)
    await expect(page.getByTestId('panel-review-acts')).toContainText('Use add-on actions on its own')
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-done')).toBeVisible()
    expect(writes(state, 'agent-setup')[0].body.changes).toContainEqual({ op: 'grant', value: 'act.addons' })
    expect(writes(state, 'delegation')[0].body.delegatedAgents[0].agentTools).toContain('addon__planner__add_task')
  })

  test('keeps the choices when the connections are checked again, and a purpose stays unticked', async ({ page }) => {
    await openPanel(page, { stored: { agents: [{ agent: 'ag1', agentTools: [], roles: ['planner'] }], connections: [{ binding: 'b1', purposes: [] }] } })
    // The panel opens at the empty role; the same agent can take it.
    await pick(page, 'ag1')
    await next(page)
    await next(page)
    await expect(page.getByTestId('tool-count')).toBeVisible()
    await next(page)
    // A connection for every purpose shows each ticked; unticking them one by
    // one ends with none, not with every one again.
    await page.getByTestId('panel-purpose-b1-questions').uncheck()
    await page.getByTestId('panel-purpose-b1-results').uncheck()
    await expect(page.getByTestId('panel-purpose-b1-questions')).not.toBeChecked()
    await expect(page.getByTestId('panel-next')).toBeDisabled()
    await page.getByTestId('panel-inbox').click()
    await page.getByTestId('panel-connections-reload').click()
    await expect(page.getByTestId('panel-inbox')).toBeChecked()
    await expect(page.getByTestId('panel-purpose-b1-questions')).not.toBeChecked()
  })

  test('warns that adding the add-on widens an agent that already acts on its own', async ({ page }) => {
    const state = await mockPlanner(page)
    state.agents.ag1.has.acts = ['act.addons']
    await page.goto('/app/addons/planner?tab=setup')
    await page.getByTestId('setup-with-agent').first().click()
    await pick(page, 'ag1')
    await next(page)
    await expect(page.getByTestId('panel-change-addon').getByRole('checkbox')).not.toBeChecked()
    await expect(page.getByTestId('panel-addon-widens')).toBeVisible()
  })

  test('asks before a save confirms what another agent may now do', async ({ page }) => {
    const stored = { agents: [{ agent: 'ag2', agentTools: [], roles: ['checker'], reconfirm: true }], connections: [] }
    await openPanel(page, { stored })
    await toReview(page)
    await expect(page.getByTestId('panel-confirm-others')).toContainText('Reporter')
    await expect(page.getByTestId('panel-apply')).toBeDisabled()
    await page.getByTestId('panel-confirm-others-tick').check()
    await expect(page.getByTestId('panel-apply')).toBeEnabled()
  })

  test('makes a new agent only when asked, and gives it nothing by itself', async ({ page }) => {
    const state = await openPanel(page)
    await page.getByTestId('panel-new-agent').click()
    expect(state.created).toEqual([])
    await page.getByTestId('panel-create-agent').click()
    await expect(page.locator('[data-testid="panel-agent"][data-agent="ag3"] input')).toBeChecked()
    expect(state.created).toEqual([{ name: 'Garden Planner helper', model: 'qwen3-8b' }])
    expect(state.writes).toEqual([])
  })

  test('opens from the fallback address, at the role asked for', async ({ page }) => {
    const state = await mockPlanner(page)
    await page.goto('/app/addons?detail=planner&setup=1&role=checker')
    await expect(panel(page)).toBeVisible()
    await expect(page.getByTestId('panel-role')).toHaveValue('checker')
    await expect(page).toHaveURL(/\/app\/addons\/planner\?tab=setup$/)
    await page.keyboard.press('Escape')
    await expect(panel(page)).toHaveCount(0)
    expect(state.writes).toEqual([])
  })

  test('opens over the add-on\'s own page, which hears only that something changed', async ({ page }) => {
    const state = await mockPlanner(page, { agentsUi: true })
    await page.goto('/app/addons/planner/home')
    await page.getByTestId('own-open-setup').click()
    await expect(panel(page)).toBeVisible()
    await expect(page).toHaveURL(/\/app\/addons\/planner\/home$/)
    await expect(page.locator('body')).toHaveAttribute('data-setup-via', 'panel')
    await expect(page.getByTestId('panel-role')).toHaveValue('checker')
    expect(state.writes).toEqual([])
    await toReview(page)
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-done')).toBeVisible()
    await expect(page.locator('body')).toHaveAttribute('data-setup-changed', /\d+/)
  })

  test('a link of an add-on to the bare address still lands on the add-on\'s page', async ({ page }) => {
    await mockPlanner(page, { agentsUi: true })
    await page.goto('/app/addons/planner/home')
    await page.getByTestId('own-open-root').click()
    await expect(page).toHaveURL(/\/app\/addons\/planner\/home$/)
    await expect(page.getByTestId('planner-home')).toBeVisible()
  })

  test('fills the screen of a phone, one step at a time', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 780 })
    await openPanel(page)
    await expect(page.getByText('Step 1 of 5: Agent')).toBeVisible()
    const box = await panel(page).boundingBox()
    expect(box.width).toBe(390)
    expect(box.height).toBeGreaterThanOrEqual(778)
  })
})

test.describe('Roles and connections of Your setup', () => {
  const stored = {
    agents: [{ agent: 'ag1', agentTools: ['web_search'], roles: ['planner'] }],
    connections: [{ binding: 'b1', purposes: ['questions'] }],
  }

  test('gives an empty role to an agent and saves it with the others', async ({ page }) => {
    const state = await mockPlanner(page, { stored })
    await page.goto('/app/addons/planner?tab=setup')
    const empty = page.locator('[data-testid="delegation-empty-role"][data-role="checker"]')
    await expect(empty).toContainText('Optional')
    await empty.getByRole('button', { name: 'Choose an agent for Checker' }).click()
    await page.getByTestId('delegation-role-agent').selectOption('ag2')
    await expect(page.getByTestId('delegation-empty-role')).toHaveCount(0)
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(1)
    const body = state.writes[0].body
    expect(body.delegatedAgents.map(a => [a.agent, a.roles])).toEqual([['ag1', ['planner']], ['ag2', ['checker']]])
    // The connections were not touched, so they are left out and kept.
    expect(body.connections).toBeUndefined()
  })

  test('does not save over a choice that another window changed', async ({ page }) => {
    const state = await mockPlanner(page, { stored: { ...stored, conversations: true } })
    await page.goto('/app/addons/planner?tab=setup')
    await page.getByTestId('delegation-inbox').click()
    await expect(page.getByTestId('delegation-savebar')).toBeVisible()
    state.delegation.conversations = false
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-error')).toContainText('changed elsewhere')
    await expect(page.getByTestId('delegation-conversations')).not.toBeChecked()
    expect(state.writes).toEqual([])
  })

  test('adds, edits and removes connections with what each is for', async ({ page }) => {
    const state = await mockPlanner(page, { stored })
    await page.goto('/app/addons/planner?tab=setup')
    await page.getByTestId('delegation-binding').click()
    const dialog = page.getByTestId('connection-picker')
    await dialog.getByRole('radio', { name: /Work/ }).check()
    await expect(page.getByTestId('connection-picker-add')).toBeDisabled()
    await page.getByTestId('connection-purpose-results').check()
    await page.getByTestId('connection-picker-add').click()
    await expect(page.getByTestId('delegation-connection')).toHaveCount(2)
    await page.getByRole('button', { name: 'Edit My bot' }).click()
    await page.getByTestId('connection-purpose-results').check()
    await page.getByTestId('connection-picker-add').click()
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(1)
    expect(state.writes[0].body.connections).toEqual([{ binding: 'b1', purposes: ['questions', 'results'] }, { binding: 'b2', purposes: ['results'] }])

    await page.getByRole('button', { name: 'Remove My bot' }).click()
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(2)
    expect(state.writes[1].body.binding).toBe('b2')
    expect(state.writes[1].body.connections).toEqual([{ binding: 'b2', purposes: ['results'] }])
  })
})

test.describe('Destination permissions', () => {
  const options = {
    notificationDestinations: true,
    purposes: [{ id: 'harvest', title: 'Harvest updates' }, { id: 'weather', title: 'Weather alerts' }],
    bindings: [
      { id: 'garden', kind: 'relay', name: 'Community garden', enabled: true, notifyChat: false, channels: [{ id: '1', label: 'East wing' }, { id: '2', label: 'West wing' }] },
      { id: 'home', kind: 'relay', name: 'Home', enabled: true, notifyChat: true, notifyLabel: 'Family', channels: [] },
    ],
  }

  test('keeps saved channels and the default while a connection is edited', async ({ page }) => {
    const state = await mockPlanner(page, {
      ...options,
      stored: {
        id: 'dlg1', addon: 'planner', binding: 'garden', model: 'qwen3-8b', agents: [], inbox: false, conversations: false, tools: [],
        connections: [{ binding: 'garden', purposes: ['harvest'], default: false, channels: ['1', '2'] }],
      },
    })
    await page.goto('/app/addons/planner?tab=setup')
    // Nothing delivers by default here, so default delivery starts closed.
    await page.getByTestId('advanced').locator('summary').click()
    await page.getByTestId('delegation-edit-connection').click()
    const dialog = page.getByTestId('connection-picker')
    await expect(dialog.getByTestId('saved-channel')).toHaveCount(2)
    await expect(dialog.getByRole('switch', { name: 'Use by default' })).not.toBeChecked()
    await dialog.getByRole('button', { name: 'Remove West wing' }).click()
    await expect(dialog.getByTestId('saved-channel')).toHaveCount(1)
    await page.getByTestId('connection-picker-add').click()
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(1)
    expect(state.writes[0].body.connections).toEqual([{ binding: 'garden', purposes: ['harvest'], default: false, channels: ['1'] }])
    await page.getByTestId('delegation-edit-connection').click()
    await dialog.getByRole('radio', { name: /Home/ }).check()
    await expect(dialog.getByText('Notification chat · Family')).toBeVisible()
    await expect(dialog.getByTestId('saved-channel')).toHaveCount(0)
    await dialog.getByRole('switch').click()
    await page.getByTestId('connection-picker-add').click()
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(2)
    expect(state.writes[1].body.connections).toEqual([{ binding: 'home', purposes: ['harvest'], default: true, channels: [] }])
  })

  test('the wizard preserves the default across purpose changes', async ({ page }) => {
    const state = await openPanel(page, options)
    await pick(page, 'ag1')
    await next(page)
    await next(page)
    await next(page)
    await expect(panel(page).getByTestId('granted-places')).toBeVisible()
    await page.getByTestId('panel-purpose-garden-harvest').check()
    await page.getByTestId('panel-purpose-garden-weather').check()
    await page.getByTestId('panel-purpose-home-weather').check()
    await panel(page).getByTestId('connection-default').last().click()
    await page.getByTestId('panel-purpose-home-harvest').check()
    await next(page)
    await page.getByTestId('panel-apply').click()
    await expect(page.getByTestId('panel-done')).toBeVisible()
    expect(writes(state, 'delegation')[0].body.connections).toEqual([
      { binding: 'garden', purposes: ['harvest', 'weather'], default: false, channels: [] },
      { binding: 'home', purposes: ['weather', 'harvest'], default: true, channels: [] },
    ])
  })
})
