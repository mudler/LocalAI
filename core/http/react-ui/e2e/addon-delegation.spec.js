import { test, expect } from './coverage-fixtures.js'
import { ADMIN, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// The details of an add-on that asks to act for the person: they pick one of
// their connections, a model and saved agents, save, and can stop it. The API
// is stubbed.

async function setup(page, { delegable = ['delegation.get', 'connector.notify', 'connector.actions', 'model.chat'], initial = {}, onPut = null, several = true } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN) }))
  await mockAddons(page, {
    apps: [{ ...installedAddon({ id: 'notes', title: 'Notes' }), delegable }],
    installed: [installedAddon({ id: 'notes', title: 'Notes' })],
  })
  await page.route('**/v1/models', route => route.fulfill({ json: { object: 'list', data: [{ id: 'qwen3-8b' }, { id: 'gemma-4b' }] } }))
  const state = { delegation: '', binding: '', model: '', agent: '', agentTools: [], toolsChanged: [], reconfirm: false, more: [], toolNamesShown: false, toolCalls: false, conversations: false, inbox: false, writes: [], ...initial }
  const tools = {
    ag1: [{ name: 'crm_lookup', writes: true, hash: 'c1' }, { name: 'web_search', writes: false, hash: 's1' }],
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
    toolChoicesUnavailable: state.unavailable === (pick || state.agent),
    toolNamesShown: state.toolNamesShown, toolCalls: state.toolCalls, conversations: state.conversations, inbox: state.inbox,
    // The first agent as above, then the others.
    delegatedAgents: state.agent
      ? [{ agent: state.agent, agentTools: state.agentTools, toolsChanged: state.toolsChanged, reconfirm: state.reconfirm }, ...state.more]
      : [],
  })
  await page.route(/\/api\/addons\/notes\/delegation(\?.*)?$/, route => {
    const req = route.request()
    if (req.method() === 'GET') return route.fulfill({ json: view(new URL(req.url()).searchParams.get('agent')) })
    state.writes.push({ method: req.method(), confirm: req.headers()['x-localai-confirm'], body: req.postDataJSON?.() })
    const refused = req.method() === 'PUT' && onPut ? onPut(req.postDataJSON(), { tools, acts }) : null
    if (refused) return route.fulfill({ status: refused.status, json: refused.json })
    if (req.method() === 'DELETE') Object.assign(state, { delegation: '', binding: '', model: '', agent: '', agentTools: [], more: [] })
    else {
      const { delegatedAgents, showToolNames, toolCalls, conversations, inbox, ...body } = req.postDataJSON()
      const [first, ...more] = delegatedAgents || [body]
      Object.assign(state, {
        delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', toolsChanged: [], reconfirm: false, toolNamesShown: Boolean(showToolNames), toolCalls: Boolean(toolCalls), conversations: Boolean(conversations), inbox: Boolean(inbox), ...body,
        agent: first.agent, agentTools: first.agentTools,
        more: more.map(a => ({ agent: a.agent, agentTools: a.agentTools, toolsChanged: [], reconfirm: false })),
      })
    }
    return route.fulfill({ json: view() })
  })
  await page.goto('/app/addons?detail=notes')
  return state
}

test.describe('What a person delegates to an add-on', () => {
  test('picks a connection and a model, saves with the own-session header, and stops', async ({ page }) => {
    const state = await setup(page)
    const section = page.getByTestId('app-delegation')
    await expect(section).toBeVisible()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    await page.getByTestId('delegation-binding').selectOption('b2')
    await expect(page.getByTestId('delegation-binding-note')).toBeVisible()
    await page.getByTestId('delegation-binding').selectOption('b1')
    await expect(page.getByTestId('delegation-binding-note')).toHaveCount(0)
    await page.getByTestId('delegation-model').selectOption('qwen3-8b')
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: 'b1', model: 'qwen3-8b', agent: '', agentTools: [], agentToolHashes: {}, agentActs: [] } })
    await page.getByTestId('delegation-stop').click()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    expect(state.writes[1].method).toBe('DELETE')
    expect(state.writes[1].confirm).toBe('notes')
    await expect(page.getByTestId('delegation-binding')).toHaveValue('')
  })

  test('offers only what the add-on asks for', async ({ page }) => {
    await setup(page, { delegable: ['model.chat'] })
    await expect(page.getByTestId('delegation-model')).toBeVisible()
    await expect(page.getByTestId('delegation-binding')).toHaveCount(0)
  })

  test('picks one of the person\'s agents and only some of its tools', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'] })
    await expect(page.getByTestId('delegation-model')).toHaveCount(0)
    await page.getByTestId('delegation-agent').selectOption('ag2')
    await expect(page.getByTestId('delegation-tool-write_file')).toBeVisible()
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(page.getByTestId('delegation-tool-write_file')).toHaveCount(0)
    // A tool that may write or act is marked and starts off; one that only
    // reads starts on.
    await expect(page.getByTestId('delegation-tool-writes-crm_lookup')).toBeVisible()
    await expect(page.getByTestId('delegation-tool-writes-web_search')).toHaveCount(0)
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: '', model: '', agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'], showToolNames: true } })
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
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
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body.toolCalls).toBe(true)
    await expect(allow).toBeChecked()
    // Taking it back is a change that can be saved.
    await allow.uncheck()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[1].body.toolCalls).toBeUndefined()
  })

  test('lets the add-on write in conversations only after the person says so', async ({ page }) => {
    const state = await setup(page, { delegable: ['conversation.get', 'conversation.post'] })
    const box = page.getByTestId('delegation-conversations')
    await expect(box).not.toBeChecked()
    await expect(page.getByTestId('delegation-save')).toBeDisabled()
    await box.check()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body.conversations).toBe(true)
    await box.uncheck()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[1].body.conversations).toBeUndefined()
  })

  test('asks the person to confirm again when an allowed tool changed', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'], toolsChanged: ['crm_lookup'], reconfirm: true },
    })
    await expect(page.getByTestId('delegation-reconfirm')).toBeVisible()
    await expect(page.getByTestId('delegation-tools-changed')).toContainText('crm_lookup')
    await expect(page.getByTestId('delegation-tool-crm_lookup')).not.toBeChecked()
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    // The choice can be saved as it is: that is the confirmation.
    await expect(page.getByTestId('delegation-save')).toBeEnabled()
    await page.getByTestId('delegation-tool-crm_lookup').check()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body).toEqual({ binding: '', model: '', agent: 'ag1', agentTools: ['crm_lookup', 'web_search'], agentToolHashes: { crm_lookup: 'c1', web_search: 's1' }, agentActs: ['act.spend'], showToolNames: true })
    await expect(page.getByTestId('delegation-reconfirm')).toHaveCount(0)
  })

  test('refuses a save when the agent changed while the page was open, and asks to review it', async ({ page }) => {
    let edited = false
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      onPut: (body, { tools }) => {
        if (edited) return null
        // The agent is edited after the page read it: web_search changed.
        edited = true
        tools.ag1 = [{ name: 'crm_lookup', writes: true, hash: 'c1' }, { name: 'web_search', writes: false, hash: 's2' }]
        return { status: 409, json: { error: { code: 409, type: 'choice_changed', message: 'The agent changed' } } }
      },
    })
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-stale')).toBeVisible()
    await expect(page.getByTestId('delegation-saved')).toHaveCount(0)
    // The changed tool is off until the person ticks it again.
    await expect(page.getByTestId('delegation-tool-web_search')).not.toBeChecked()
    expect(state.agent).toBe('')
    await page.getByTestId('delegation-tool-web_search').check()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[1].body.agentToolHashes).toEqual({ web_search: 's2' })
    await expect(page.getByTestId('delegation-stale')).toHaveCount(0)
  })

  test('lets the person choose several agents, each with its own tools', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'] })
    const blocks = page.getByTestId('delegation-agent-block')
    await expect(blocks).toHaveCount(1)
    await expect(page.getByTestId('delegation-add-agent')).toHaveCount(0)
    await blocks.nth(0).getByTestId('delegation-agent').selectOption('ag1')
    await page.getByTestId('delegation-add-agent').click()
    await expect(blocks).toHaveCount(2)
    // An agent is chosen once.
    await expect(blocks.nth(1).getByTestId('delegation-agent').locator('option')).toHaveText(['None', 'Writer'])
    await blocks.nth(1).getByTestId('delegation-agent').selectOption('ag2')
    await expect(blocks.nth(1).getByTestId('delegation-tool-write_file')).not.toBeChecked()
    await blocks.nth(1).getByTestId('delegation-tool-write_file').check()
    await expect(blocks.nth(0).getByTestId('delegation-tool-write_file')).toHaveCount(0)
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body).toEqual({ binding: '', model: '', showToolNames: true, delegatedAgents: [
      { agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'] },
      { agent: 'ag2', agentTools: ['write_file'], agentToolHashes: { write_file: 'w1' }, agentActs: [] },
    ] })
    // Both come back as saved.
    await page.reload()
    await expect(blocks).toHaveCount(2)
    await expect(blocks.nth(1).getByTestId('delegation-agent')).toHaveValue('ag2')
    await expect(blocks.nth(1).getByTestId('delegation-tool-write_file')).toBeChecked()
    await expect(page.getByTestId('delegation-save')).toBeDisabled()
    // Removing one leaves the other, in the single-agent form.
    await blocks.nth(0).getByTestId('delegation-remove-agent').click()
    await expect(blocks).toHaveCount(1)
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[1].body).toEqual({ binding: '', model: '', agent: 'ag2', agentTools: ['write_file'], agentToolHashes: { write_file: 'w1' }, agentActs: [], showToolNames: true })
  })

  test('says that the add-on sees the ticked tool names, and asks again for a choice made before', async ({ page }) => {
    const state = await setup(page, {
      delegable: ['agent.run', 'agent.result'],
      initial: { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', agent: 'ag1', agentTools: ['web_search'] },
    })
    await expect(page.getByTestId('delegation-intro')).toContainText('names of the tools you tick')
    await expect(page.getByTestId('delegation-names-hidden')).toBeVisible()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body.showToolNames).toBe(true)
    await expect(page.getByTestId('delegation-names-hidden')).toHaveCount(0)
    await expect(page.getByTestId('delegation-save')).toBeDisabled()
  })

  test('offers one agent to an add-on built before several, and asks to remove extras', async ({ page }) => {
    const state = await setup(page, { delegable: ['agent.run', 'agent.result'], several: false })
    await page.getByTestId('delegation-agent').selectOption('ag1')
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await expect(page.getByTestId('delegation-add-agent')).toHaveCount(0)
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    // Two were chosen for a newer version of the add-on.
    state.more = [{ agent: 'ag2', agentTools: [], toolsChanged: [], reconfirm: false }]
    await page.reload()
    await expect(page.getByTestId('delegation-one-agent')).toBeVisible()
    await expect(page.getByTestId('delegation-save')).toBeDisabled()
    await expect(page.getByTestId('delegation-stop')).toBeEnabled()
    await page.getByTestId('delegation-remove-agent').nth(1).click()
    await expect(page.getByTestId('delegation-one-agent')).toHaveCount(0)
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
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
    const blocks = page.getByTestId('delegation-agent-block')
    await expect(blocks).toHaveCount(2)
    await expect(blocks.nth(0).getByTestId('delegation-agent-unavailable')).toBeVisible()
    await expect(blocks.nth(0).getByTestId('delegation-agent-tools')).toHaveCount(0)
    await expect(blocks.nth(1).getByTestId('delegation-tool-write_file')).toBeChecked()
    await expect(page.getByTestId('delegation-save')).toBeDisabled()
    await expect(page.getByTestId('delegation-stop')).toBeEnabled()
    await blocks.nth(1).getByTestId('delegation-tool-write_file').uncheck()
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body.delegatedAgents).toEqual([
      { agent: 'ag1', agentTools: ['web_search'], agentToolHashes: {}, agentActs: [] },
      { agent: 'ag2', agentTools: [], agentToolHashes: {}, agentActs: [] },
    ])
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
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0].body.inbox).toBe(true)
    await expect(box).toBeChecked()
    await box.uncheck()
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(2)
    expect(state.writes[1].body.inbox).toBeUndefined()
  })
})
