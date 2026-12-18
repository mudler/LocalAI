import { test, expect } from './coverage-fixtures.js'
import { ADMIN, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// Your setup on the page of an add-on that asks to act for the person: they
// pick one of their connections, a model and saved agents, save, and can stop
// it. The API is stubbed.

async function setup(page, { delegable = ['delegation.get', 'connector.notify', 'connector.actions', 'model.chat'], initial = {}, onPut = null, several = true } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN) }))
  await mockAddons(page, {
    apps: [{ ...installedAddon({ id: 'notes', title: 'Notes' }), delegable }],
    installed: [installedAddon({ id: 'notes', title: 'Notes' })],
  })
  await page.route('**/v1/models', route => route.fulfill({ json: { object: 'list', data: [{ id: 'qwen3-8b' }, { id: 'gemma-4b' }] } }))
  const state = { delegation: '', binding: '', model: '', agent: '', agentTools: [], toolsChanged: [], reconfirm: false, more: [], toolNamesShown: false, toolCalls: false, conversations: false, inbox: false, writes: [], ...initial }
  const tools = state.tools || {
    ag1: [{ name: 'crm_lookup', writes: true, hash: 'c1' }, { name: 'web_search', writes: false, defaultOn: true, hash: 's1' }],
    ag2: [{ name: 'write_file', writes: true, hash: 'w1' }],
  }
  const acts = { ag1: ['act.spend'], ag2: [] }
  const view = (pick) => ({
    asks: delegable, delegation: state.delegation, binding: state.binding, model: state.model,
    bindings: [{ id: 'b1', kind: 'telegram', name: 'My bot', enabled: true, notifyChat: true, buttons: true },
      { id: 'b2', kind: 'slack', name: 'Work', enabled: true, notifyChat: false, buttons: true }],
    agent: state.agent, agentTools: state.agentTools, toolsChanged: state.toolsChanged, reconfirm: state.reconfirm,
    agents: delegable.some(o => o === 'agent.run' || o === 'tool.call') ? [{ id: 'ag1', name: 'Researcher' }, { id: 'ag2', name: 'Writer' }] : [],
    toolChoices: tools[pick || state.agent] || [],
    toolActs: acts[pick || state.agent] || [],
    severalAgents: several,
    inheritTools: state.inheritTools,
    toolChoicesUnavailable: state.unavailable === (pick || state.agent),
    toolNamesShown: state.toolNamesShown, toolCalls: state.toolCalls, conversations: state.conversations, inbox: state.inbox,
    // The first agent as above, then the others.
    delegatedAgents: state.agent
      ? [{ agent: state.agent, agentTools: state.agentTools, toolsChanged: state.toolsChanged, reconfirm: state.reconfirm, toolMode: state.toolMode, excludedTools: state.excludedTools }, ...state.more]
      : [],
  })
  await page.route(/\/api\/addons\/notes\/delegation(\?.*)?$/, route => {
    const req = route.request()
    if (req.method() === 'GET') return route.fulfill({ json: view(new URL(req.url()).searchParams.get('agent')) })
    state.writes.push({ method: req.method(), confirm: req.headers()['x-localai-confirm'], body: req.postDataJSON?.() })
    const refused = req.method() === 'PUT' && onPut ? onPut(req.postDataJSON(), { tools, acts }) : null
    if (refused) return route.fulfill({ status: refused.status, json: refused.json })
    if (req.method() === 'DELETE') Object.assign(state, { delegation: '', binding: '', model: '', agent: '', agentTools: [], more: [], toolCalls: false, conversations: false, inbox: false, toolNamesShown: false })
    else {
      const { delegatedAgents, showToolNames, toolCalls, conversations, inbox, ...body } = req.postDataJSON()
      const [first, ...more] = delegatedAgents || [body]
      Object.assign(state, {
        delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', toolsChanged: [], reconfirm: false, toolNamesShown: Boolean(showToolNames), toolCalls: Boolean(toolCalls), conversations: Boolean(conversations), inbox: Boolean(inbox), ...body,
        agent: first.agent, agentTools: first.agentTools,
        more: more.map(a => {
          const was = state.more.find(x => x.agent === a.agent)
          // The server keeps what waits for an agent nobody reviewed.
          const waits = a.keepChanged && was
          return { agent: a.agent, agentTools: a.agentTools, toolsChanged: waits ? was.toolsChanged : [], reconfirm: Boolean(waits && was.reconfirm) }
        }),
      })
    }
    return route.fulfill({ json: view() })
  })
  await page.goto('/app/addons/notes?tab=setup')
  return state
}

const blocks = (page) => page.getByTestId('delegation-agent-block')
const picker = (page) => page.getByTestId('delegation-agent-tools')

// Opens the tools of the nth agent; back() returns to the setup.
const openTools = async (page, nth = 0) => {
  await blocks(page).nth(nth).getByTestId('delegation-tools').click()
  await expect(picker(page)).toBeVisible()
}
const back = (page) => page.getByTestId('tool-picker-back').click()

const chooseConnection = async (page, id) => {
  await page.getByTestId('delegation-binding').click()
  await page.getByTestId('connection-picker').locator(`input[value="${id}"]`).check()
  await page.getByTestId('connection-picker-add').click()
}

// A save is done when the server has it and the bar is gone.
const save = async (page, state, count) => {
  await page.getByTestId('delegation-save').click()
  await expect.poll(() => state.writes.length).toBe(count)
  await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
}

const removeAgent = async (page, nth) => {
  await blocks(page).nth(nth).getByRole('button', { name: /More actions|Actions for/ }).click()
  await page.getByTestId('delegation-remove-agent').click()
}

test.describe('What a person delegates to an add-on', () => {
  test('picks a connection and a model, saves with the own-session header, and stops', async ({ page }) => {
    const state = await setup(page)
    await expect(page.getByTestId('app-delegation')).toBeVisible()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    await chooseConnection(page, 'b2')
    await expect(page.getByTestId('delegation-binding-note')).toBeVisible()
    await chooseConnection(page, 'b1')
    await expect(page.getByTestId('delegation-binding-note')).toHaveCount(0)
    await page.getByTestId('delegation-model').selectOption('qwen3-8b')
    await expect(page.getByTestId('delegation-savebar')).toContainText('qwen3-8b')
    await save(page, state, 1)
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: 'b1', model: 'qwen3-8b', agent: '', agentTools: [], agentToolHashes: {}, agentActs: [] } })
    await page.getByTestId('delegation-stop').click()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    expect(state.writes[1].method).toBe('DELETE')
    expect(state.writes[1].confirm).toBe('notes')
    await expect(page.getByTestId('delegation-connection')).toHaveCount(0)
  })

  test('discards the edits without sending anything', async ({ page }) => {
    const state = await setup(page)
    await page.getByTestId('delegation-model').selectOption('qwen3-8b')
    await page.getByTestId('delegation-discard').click()
    await expect(page.getByTestId('delegation-model')).toHaveValue('')
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    expect(state.writes).toEqual([])
  })

  test('offers only what the add-on asks for', async ({ page }) => {
    await setup(page, { delegable: ['model.chat'] })
    await expect(page.getByTestId('delegation-model')).toBeVisible()
    await expect(page.getByTestId('delegation-binding')).toHaveCount(0)
    await expect(blocks(page)).toHaveCount(0)
  })

  test('picks one of the person\'s agents and only some of its tools', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'] })
    await expect(page.getByTestId('delegation-model')).toHaveCount(0)
    await page.getByTestId('delegation-agent').selectOption('ag2')
    await openTools(page)
    await expect(page.getByTestId('delegation-tool-write_file')).toBeVisible()
    await back(page)
    await page.getByTestId('delegation-change-agent').click()
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await openTools(page)
    await expect(page.getByTestId('delegation-tool-write_file')).toHaveCount(0)
    // A tool that may write or act is marked and starts off; one that only
    // reads starts on.
    await expect(page.getByTestId('delegation-tool-writes-crm_lookup')).toBeVisible()
    await expect(page.getByTestId('delegation-tool-writes-web_search')).toHaveCount(0)
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await save(page, state, 1)
    expect(state.writes[0]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: '', model: '', agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'], showToolNames: true } })
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
    await back(page)
    await page.getByTestId('delegation-stop').click()
    await expect(page.getByTestId('delegation-agent')).toHaveValue('')
  })

  test('lets the add-on read with the ticked tools only after the person says so', async ({ page }) => {
    const state = await setup(page, { delegable: ['tool.call'] })
    const allow = page.getByTestId('delegation-tool-calls')
    await expect(allow).toBeDisabled()
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(allow).not.toBeChecked()
    await allow.check()
    await save(page, state, 1)
    expect(state.writes[0].body.toolCalls).toBe(true)
    await expect(allow).toBeChecked()
    // Taking it back is a change that can be saved.
    await allow.uncheck()
    await save(page, state, 2)
    expect(state.writes[1].body.toolCalls).toBeUndefined()
  })

  test('lets the add-on write in conversations only after the person says so', async ({ page }) => {
    const state = await setup(page, { delegable: ['conversation.get', 'conversation.post'] })
    const box = page.getByTestId('delegation-conversations')
    await expect(box).not.toBeChecked()
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    await box.check()
    await save(page, state, 1)
    expect(state.writes[0].body.conversations).toBe(true)
    await box.uncheck()
    await save(page, state, 2)
    expect(state.writes[1].body.conversations).toBeUndefined()
  })

  test('keeps the warning of the second agent after a review of the first', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: {
        delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'], toolsChanged: ['crm_lookup'], reconfirm: true,
        more: [{ agent: 'ag2', agentTools: [], toolsChanged: ['write_file'], reconfirm: true }],
      },
    })
    const attention = page.getByTestId('setup-attention')
    await expect(attention.locator('[data-kind="toolsChanged"]')).toHaveCount(2)
    await attention.getByRole('button').first().click()
    await page.getByTestId('delegation-tool-crm_lookup').check()
    // The save does not speak for the agent whose tools were not opened.
    await expect(page.getByTestId('delegation-save-confirms')).toHaveCount(1)
    await expect(page.getByTestId('delegation-save-confirms')).toContainText('Researcher')
    // No bar is left whose Save would confirm that agent unseen.
    await save(page, state, 1)
    await back(page)
    await expect(attention).toHaveAttribute('data-kind', 'toolsChanged')
    await expect(attention).toContainText('Writer')
    expect(state.writes[0].body.delegatedAgents.map(a => [a.agent, Boolean(a.keepChanged)])).toEqual([['ag1', false], ['ag2', true]])
    // The second agent's own review ends its warning.
    await attention.getByRole('button').click()
    await page.getByTestId('delegation-tool-write_file').check()
    await save(page, state, 2)
    expect(state.writes[1].body.delegatedAgents.some(a => a.keepChanged)).toBe(false)
    await back(page)
    await expect(attention).toHaveCount(0)
  })

  test('asks the person to confirm again when an allowed tool changed', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'], toolsChanged: ['crm_lookup'], reconfirm: true },
    })
    await expect(page.getByTestId('delegation-reconfirm')).toBeVisible()
    await expect(page.getByTestId('delegation-tools-changed')).toContainText('crm_lookup')
    await expect(page.getByTestId('setup-needs-chip')).toBeVisible()
    // The choice can be saved as it is: that is the confirmation.
    await expect(page.getByTestId('delegation-save')).toBeEnabled()
    await expect(page.getByTestId('delegation-discard')).toHaveCount(0)
    await page.getByTestId('setup-attention').getByRole('button').click()
    await expect(page.getByTestId('delegation-tool-changed-crm_lookup')).toBeVisible()
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await page.getByTestId('delegation-tool-crm_lookup').check()
    await save(page, state, 1)
    expect(state.writes[0].body).toEqual({ binding: '', model: '', agent: 'ag1', agentTools: ['crm_lookup', 'web_search'], agentToolHashes: { crm_lookup: 'c1', web_search: 's1' }, agentActs: ['act.spend'], showToolNames: true })
    await back(page)
    await expect(page.getByTestId('delegation-reconfirm')).toHaveCount(0)
    await expect(page.getByTestId('setup-needs-chip')).toHaveCount(0)
  })

  test('refuses a save when the agent changed while the page was open, and asks to review it', async ({ page }) => {
    let edited = false
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      onPut: (body, { tools }) => {
        if (edited) return null
        // The agent is edited after the page read it: web_search changed.
        edited = true
        tools.ag1 = [{ name: 'crm_lookup', writes: true, hash: 'c1' }, { name: 'web_search', writes: false, defaultOn: true, hash: 's2' }]
        return { status: 409, json: { error: { code: 409, type: 'choice_changed', message: 'The agent changed' } } }
      },
    })
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(page.getByTestId('delegation-tool-count')).toContainText('1 of 2')
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-stale')).toBeVisible()
    await expect(page.getByTestId('delegation-saved')).toHaveCount(0)
    // The changed tool is off until the person ticks it again.
    await page.getByTestId('delegation-stale').getByRole('button').click()
    await expect(page.getByTestId('delegation-tool-web_search')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-changed-web_search')).toBeVisible()
    expect(state.agent).toBe('')
    await page.getByTestId('delegation-tool-web_search').check()
    await save(page, state, 2)
    expect(state.writes[1].body.agentToolHashes).toEqual({ web_search: 's2' })
    await back(page)
    await expect(page.getByTestId('delegation-stale')).toHaveCount(0)
  })

  test('lets the person choose several agents, each with its own tools', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'] })
    await expect(blocks(page)).toHaveCount(1)
    await expect(page.getByTestId('delegation-add-agent')).toHaveCount(0)
    await blocks(page).nth(0).getByTestId('delegation-agent').selectOption('ag1')
    await page.getByTestId('delegation-add-agent').click()
    await expect(blocks(page)).toHaveCount(2)
    // An agent is chosen once.
    await expect(blocks(page).nth(1).getByTestId('delegation-agent').locator('option')).toHaveText(['None', 'Writer'])
    await blocks(page).nth(1).getByTestId('delegation-agent').selectOption('ag2')
    await openTools(page, 1)
    await expect(page.getByTestId('delegation-tool-write_file')).not.toBeChecked()
    await page.getByTestId('delegation-tool-write_file').check()
    await back(page)
    await save(page, state, 1)
    expect(state.writes[0].body).toEqual({ binding: '', model: '', showToolNames: true, delegatedAgents: [
      { agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'] },
      { agent: 'ag2', agentTools: ['write_file'], agentToolHashes: { write_file: 'w1' }, agentActs: [] },
    ] })
    // Both come back as saved.
    await page.reload()
    await expect(blocks(page)).toHaveCount(2)
    await expect(blocks(page).nth(1)).toHaveAttribute('data-agent', 'ag2')
    await expect(blocks(page).nth(1).getByTestId('delegation-tool-count')).toContainText('1 of 1')
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    // Removing one leaves the other, in the single-agent form.
    await removeAgent(page, 0)
    await expect(blocks(page)).toHaveCount(1)
    await save(page, state, 2)
    expect(state.writes[1].body).toEqual({ binding: '', model: '', agent: 'ag2', agentTools: ['write_file'], agentToolHashes: { write_file: 'w1' }, agentActs: [], showToolNames: true })
  })

  test('says that the add-on sees the ticked tool names, and asks again for a choice made before', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'] },
    })
    await expect(page.getByTestId('delegation-intro')).toContainText('names of the tools you tick')
    await expect(page.getByTestId('delegation-names-hidden')).toBeVisible()
    await save(page, state, 1)
    expect(state.writes[0].body.showToolNames).toBe(true)
    await expect(page.getByTestId('delegation-names-hidden')).toHaveCount(0)
  })

  test('offers one agent to an add-on built before several, and asks to remove extras', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'], several: false })
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(page.getByTestId('delegation-tool-count')).toContainText('1 of 2')
    await expect(page.getByTestId('delegation-add-agent')).toHaveCount(0)
    await save(page, state, 1)
    // Two were chosen for a newer version of the add-on.
    state.more = [{ agent: 'ag2', agentTools: [], toolsChanged: [], reconfirm: false }]
    await page.reload()
    await expect(page.getByTestId('delegation-one-agent')).toBeVisible()
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    await expect(page.getByTestId('delegation-stop')).toBeEnabled()
    await removeAgent(page, 1)
    await expect(page.getByTestId('delegation-one-agent')).toHaveCount(0)
    await save(page, state, 2)
    expect(state.writes[1].body.agent).toBe('ag1')
  })

  test('keeps the page, the other agents and Stop when one agent cannot be read', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: {
        delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'], toolNamesShown: true,
        more: [{ agent: 'ag2', agentTools: ['write_file'], toolsChanged: [], reconfirm: false }],
        unavailable: 'ag1',
      },
    })
    await expect(blocks(page)).toHaveCount(2)
    await expect(blocks(page).nth(0).getByTestId('delegation-agent-unavailable')).toBeVisible()
    await expect(blocks(page).nth(0).getByTestId('delegation-tools')).toBeDisabled()
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    await expect(page.getByTestId('delegation-stop')).toBeEnabled()
    await openTools(page, 1)
    await expect(page.getByTestId('delegation-tool-write_file')).toBeChecked()
    await page.getByTestId('delegation-tool-write_file').uncheck()
    await save(page, state, 1)
    expect(state.writes[0].body.delegatedAgents).toEqual([
      { agent: 'ag1', agentTools: ['web_search'], agentToolHashes: {}, agentActs: [] },
      { agent: 'ag2', agentTools: [], agentToolHashes: {}, agentActs: [] },
    ])
    // No Undo: one of the agents could not be read, so it cannot be exact.
    await expect(page.getByTestId('delegation-saved').getByRole('button', { name: 'Undo' })).toHaveCount(0)
    await back(page)
    await page.getByTestId('delegation-stop').click()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    expect(state.writes[1].method).toBe('DELETE')
  })

  test('keeps notifications off until the person ticks them', async ({ page }) => {
    const state = await setup(page, { delegable: ['delegation.get', 'inbox.post'] })
    const box = page.getByTestId('delegation-inbox')
    await expect(box).not.toBeChecked()
    await expect(page.getByTestId('delegation-binding')).toHaveCount(0)
    await box.check()
    await save(page, state, 1)
    expect(state.writes[0].body.inbox).toBe(true)
    await expect(box).toBeChecked()
    await box.uncheck()
    await save(page, state, 2)
    expect(state.writes[1].body.inbox).toBeUndefined()
  })

  test('undoes a save back to what the person had, and no further', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result', 'inbox.post'],
      initial: { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'], toolNamesShown: true },
    })
    await page.getByTestId('delegation-inbox').check()
    await openTools(page)
    await page.getByTestId('delegation-tool-crm_lookup').check()
    await save(page, state, 1)
    await page.getByTestId('delegation-saved').getByRole('button', { name: 'Undo' }).click()
    await expect(page.getByTestId('delegation-undone')).toBeVisible()
    expect(state.writes[1]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: '', model: '', agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'], showToolNames: true } })
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
  })

  test('undoes a first setup by stopping everything', async ({ page }) => {
    const state = await setup(page, { delegable: ['inbox.post'] })
    await page.getByTestId('delegation-inbox').check()
    await save(page, state, 1)
    await page.getByTestId('delegation-saved').getByRole('button', { name: 'Undo' }).click()
    await expect(page.getByTestId('delegation-undone')).toBeVisible()
    expect(state.writes[1].method).toBe('DELETE')
    await expect(page.getByTestId('delegation-inbox')).not.toBeChecked()
  })

  test('does not undo over a change made since the save', async ({ page }) => {
    const state = await setup(page, { delegable: ['inbox.post', 'conversation.post'] })
    await page.getByTestId('delegation-inbox').check()
    await save(page, state, 1)
    // Another window stops the add-on.
    Object.assign(state, { delegation: '', inbox: false })
    await page.getByTestId('delegation-saved').getByRole('button', { name: 'Undo' }).click()
    await expect(page.getByTestId('delegation-error')).toContainText('Nothing was undone')
    expect(state.writes).toHaveLength(1)
  })

  test('shows in the rail what is saved, not what is only edited', async ({ page }) => {
    const state = await setup(page, { delegable: ['inbox.post'] })
    const rail = page.getByTestId('setup-rail')
    await expect(rail.getByTestId('setup-state')).toContainText('Not set up')
    await page.getByTestId('delegation-inbox').check()
    await expect(rail.locator('[data-line="inbox"]')).toHaveCount(0)
    await save(page, state, 1)
    await expect(rail.locator('[data-line="inbox"]')).toBeVisible()
    await expect(rail.getByTestId('setup-state')).toContainText('Ready')
  })

  test('warns before leaving with edits that are not saved', async ({ page }) => {
    await setup(page, { delegable: ['inbox.post'] })
    await page.getByTestId('delegation-inbox').check()
    // Another tab of the same page keeps the draft.
    await page.getByTestId('addon-detail-tab-overview').click()
    await page.getByTestId('addon-detail-tab-setup').click()
    await expect(page.getByTestId('delegation-inbox')).toBeChecked()
    await page.getByRole('link', { name: 'Add-ons', exact: true }).first().click()
    await expect(page.getByRole('alertdialog')).toBeVisible()
  })

  const shell = {
    ag1: [
      { name: 'bash', title: 'Bash', description: 'Run a command.', writes: true, hash: 'b1', source: 'Sandbox', sourceKind: 'addon' },
      { name: 'send_mail', title: 'Send mail', description: 'Send a message.', writes: true, hash: 'm1', source: 'Mail', sourceKind: 'builtin' },
      { name: 'web_search', title: 'Web search', description: 'Search the web.', writes: false, defaultOn: true, hash: 's1', source: 'Mail', sourceKind: 'builtin' },
    ],
    ag2: [],
  }
  const runner = { delegable: ['agent.run', 'agent.result'] }
  // Set SETUP_SHOTS to a folder to keep a picture of each state.
  const shot = async (page, name) => {
    if (process.env.SETUP_SHOTS) await page.screenshot({ path: `${process.env.SETUP_SHOTS}/${name}.png`, fullPage: true })
  }

  test('gives a new setup every tool of the agent, each with a switch to turn it off', async ({ page }) => {
    const state = await setup(page, { ...runner, initial: { inheritTools: true, tools: shell } })
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await openTools(page)
    await expect(page.getByTestId('delegation-tool-bash')).toBeChecked()
    await expect(page.getByTestId('delegation-tool-send_mail')).toBeChecked()
    await expect(page.getByTestId('follow-offer')).toHaveCount(0)
    await shot(page, 'new-setup')
    await page.getByTestId('delegation-tool-send_mail').click()
    await expect(page.getByTestId('delegation-tool-send_mail')).not.toBeChecked()
    await back(page)
    await expect(page.getByTestId('delegation-tool-count')).toHaveText('2 of 3 tools on')
    await save(page, state, 1)
    expect(state.writes[0].body).toMatchObject({ toolMode: 'inherit', excludedTools: ['send_mail'], agentTools: ['web_search'] })
  })

  const listed = {
    inheritTools: true, tools: shell, delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1',
    agentTools: ['web_search'], toolNamesShown: true,
  }

  test('keeps a ticked list until the person switches, and shows what the switch adds', async ({ page }) => {
    const state = await setup(page, { ...runner, initial: listed })
    await expect(page.getByTestId('follow-adds')).toHaveText('Adds 2 tools: Bash and Send mail')
    await expect(page.getByTestId('delegation-savebar')).toHaveCount(0)
    await shot(page, 'existing-setup-offer')
    await page.getByTestId('follow-switch').click()
    await expect(page.getByTestId('follow-offer')).toHaveCount(0)
    await expect(page.getByTestId('delegation-savebar')).toContainText('follows the agent')
    expect(state.writes).toEqual([])
    await save(page, state, 1)
    expect(state.writes[0].body).toMatchObject({ toolMode: 'inherit', excludedTools: [], agentTools: ['web_search'] })
  })

  // Sandbox cannot work: its stored tool is listed as unavailable, and the
  // stand-in says that others may be missing.
  const away = { ag1: [...shell.ag1.slice(1), { ...shell.ag1[0], unavailable: true }, { name: 'addon__sandbox__unavailable', hash: 'u1', source: 'Sandbox', sourceKind: 'addon', writes: true, standIn: true }], ag2: [] }

  test('labels a tool that is unavailable now and keeps it on a save', async ({ page }) => {
    const state = await setup(page, { ...runner, initial: { ...listed, tools: away, agentTools: ['bash', 'web_search'] } })
    await expect(page.getByTestId('delegation-tools-away')).toBeVisible()
    await openTools(page)
    await expect(page.getByTestId('tools-standin')).toContainText('The ones you ticked stay allowed, listed or not.')
    await expect(page.getByTestId('delegation-tool-unavailable-bash')).toBeVisible()
    await expect(page.getByTestId('delegation-tool-bash')).toBeChecked()
    await expect(page.getByTestId('delegation-tool-addon__sandbox__unavailable')).toHaveCount(0)
    await shot(page, 'tool-unavailable')
    await picker(page).getByRole('button', { name: /Mail/ }).first().click()
    await page.getByTestId('delegation-tool-send_mail').check()
    await back(page)
    await save(page, state, 1)
    expect(state.writes[0].body).toMatchObject({ toolMode: 'list', agentTools: ['bash', 'send_mail', 'web_search'] })
  })

  test('labels an unavailable tool also when the runs follow the agent', async ({ page }) => {
    const state = await setup(page, { ...runner, initial: { ...listed, tools: away, toolMode: 'inherit', excludedTools: [], agentTools: ['bash', 'web_search'] } })
    await openTools(page)
    await expect(page.getByTestId('tools-standin')).toContainText('Its tools stay allowed, listed or not, unless you switched them off.')
    await expect(page.getByTestId('delegation-tool-unavailable-bash')).toBeVisible()
    await expect(page.getByTestId('delegation-tool-bash')).toBeChecked()
    await shot(page, 'tool-unavailable-follow')
    expect(state.writes).toEqual([])
  })
})
