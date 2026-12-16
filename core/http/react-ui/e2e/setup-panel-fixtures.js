import { ADMIN, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// A made-up add-on, Garden Planner, that works through an agent of the person:
// it suggests changes to the agent, has two roles and two purposes of
// messages. The API is stubbed as the server answers it: it keeps what is
// written, so a spec can follow a setup and its undo.

export const ADDON = 'planner'
export const DIGEST = 'a'.repeat(64)
export const DELEGABLE = ['delegation.get', 'agent.run', 'agent.result', 'tool.call', 'connector.notify', 'conversation.post']
export const SUGGESTED = 'When the planner asks, read the beds first.\n<b>Never</b> invent a plant.'

const text = (id, title, description, required = false) => ({ id, title, description, required })
export const ROLES = [text('planner', 'Planner', 'Plans the week.', true), text('checker', 'Checker', 'Looks over the plan.')]
export const PURPOSES = [text('questions', 'Questions', 'When it needs an answer.'), text('results', 'Results', 'When a plan is ready.')]
export const BINDINGS = [
  { id: 'b1', kind: 'telegram', name: 'My bot', enabled: true, notifyChat: true, buttons: true },
  { id: 'b2', kind: 'slack', name: 'Work', enabled: true, notifyChat: true, buttons: false },
]

// defaultOn is the server's word; here every reading tool that is not private.
const tool = (name, title, extra = {}) => {
  const t = { name, title, description: `${title}.`, writes: false, private: false, source: 'Garden Planner', sourceKind: 'addon', hash: `h-${name}`, ...extra }
  return { ...t, defaultOn: !t.writes && !t.private }
}
const OWN = [
  tool('addon__planner__list_beds', 'List the beds'),
  tool('addon__planner__add_task', 'Add a task', { writes: true }),
]
const BUILTIN = [
  tool('web_search', 'Search the web', { source: 'Web', sourceKind: 'builtin' }),
  tool('search_files', 'Search your files', { source: 'Files', sourceKind: 'builtin', private: true }),
]

export async function mockPlanner(page, options = {}) {
  const {
    stored = null, onPut = null, onSetup = null, shared = true, agentsUi = false, roles = ROLES, purposes = PURPOSES,
    user = ADMIN,
  } = options
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, { addons: true, chats: true }) }))
  const addon = { id: ADDON, name: ADDON, title: 'Garden Planner', description: 'Plans the beds.', icon: undefined }
  const ui = agentsUi
    ? { ui: { entry: `/api/addons/${ADDON}/assets/${DIGEST}/index.js`, css: [], sdk: { min: 2, max: 2 }, pages: ['home'], navigation: [] } }
    : {}
  await mockAddons(page, {
    apps: [app({ ...addon, ...ui, mainPage: `/app/addons/${ADDON}/home`, delegable: DELEGABLE, delegationSetup: true, severalAgents: true, tools: ['list_beds', 'add_task'] })],
    installed: [installedAddon({ ...addon })],
  })
  await page.route('**/v1/models', route => route.fulfill({ json: { object: 'list', data: [{ id: 'qwen3-8b' }] } }))

  const state = {
    writes: [], previews: [], created: [], delegation: stored,
    agents: {
      ag1: { id: 'ag1', name: 'Gardener', instructions: 'You look after a garden.', model: 'qwen3-8b', revision: 'r1', has: { addon: false, skills: [], instructions: false, acts: [] } },
      ag2: { id: 'ag2', name: 'Reporter', instructions: '', model: 'qwen3-8b', revision: 'r1', has: { addon: true, skills: ['planting'], instructions: false, acts: ['act.addons'] } },
    },
  }
  // An agent that already works for the add-on has it.
  for (const a of stored?.agents || []) state.agents[a.agent].has.addon = true
  const toolsOf = (id, query = new URLSearchParams()) => {
    const has = state.agents[id]?.has
    if (!has) return []
    const addonOn = has.addon || query.get('withAddon') === 'true'
    return [...(addonOn ? OWN : []), ...BUILTIN]
  }
  const actsOf = (id, query = new URLSearchParams()) => [...new Set([...(state.agents[id]?.has.acts || []), ...query.getAll('withGrant')])].sort()

  const view = (pick, query) => {
    const d = state.delegation
    const kept = d?.agents || []
    const first = pick || kept[0]?.agent || ''
    return {
      asks: DELEGABLE, delegation: d ? 'dlg_aaaaaaaaaaaaaaaaaaaa' : '', binding: d?.connections?.[0]?.binding || '', model: '',
      connections: d?.connections || [], roles, purposes, bindings: options.bindings || BINDINGS, notificationDestinations: options.notificationDestinations, severalAgents: true,
      agents: Object.values(state.agents).map(a => ({ id: a.id, name: a.name })),
      agent: first, toolChoices: toolsOf(first, query), toolActs: actsOf(first, query),
      toolCalls: Boolean(d?.toolCalls), conversations: Boolean(d?.conversations), inbox: Boolean(d?.inbox), toolNamesShown: Boolean(d),
      // As the server: a ticked tool the agent no longer has is listed as
      // changed, not as ticked.
      delegatedAgents: kept.map(a => {
        const has = toolsOf(a.agent).map(x => x.name)
        return { ...a, agentTools: a.agentTools.filter(n => has.includes(n)), toolsChanged: a.agentTools.filter(n => !has.includes(n)), reconfirm: Boolean(a.reconfirm) }
      }),
    }
  }

  await page.route(new RegExp(`/api/addons/${ADDON}/delegation(\\?.*)?$`), route => {
    const req = route.request()
    const query = new URL(req.url()).searchParams
    if (req.method() === 'GET') {
      if (query.has('withAddon') || query.has('withSkill') || query.has('withGrant')) state.previews.push(query.toString())
      return route.fulfill({ json: view(query.get('agent'), query) })
    }
    const body = req.method() === 'PUT' ? req.postDataJSON() : null
    state.writes.push({ route: 'delegation', method: req.method(), confirm: req.headers()['x-localai-confirm'], body })
    const refused = body && onPut ? onPut(body, state) : null
    if (refused) return route.fulfill({ status: refused.status, json: { error: refused.error } })
    if (!body) state.delegation = null
    else {
      const list = body.delegatedAgents || (body.agent ? [body] : [])
      state.delegation = {
        agents: list.map(a => ({ agent: a.agent, agentTools: a.agentTools, roles: a.roles || [] })),
        connections: body.connections || (body.binding ? [{ binding: body.binding, purposes: [] }] : []),
        toolCalls: body.toolCalls, conversations: body.conversations, inbox: body.inbox,
      }
    }
    return route.fulfill({ json: view() })
  })

  await page.route(new RegExp(`/api/addons/${ADDON}/agent-setup(\\?.*)?$`), route => {
    const req = route.request()
    if (req.method() === 'GET') {
      return route.fulfill({ json: {
        addon: ADDON, roles,
        suggestion: { skills: ['planting'], instructions: SUGGESTED, acts: [{ grant: 'act.addons', reason: 'It adds tasks while you are away.', widens: true }], maxInstructions: 2000 },
        agents: Object.values(state.agents).map(a => ({ id: a.id, name: a.name, revision: a.revision, has: a.has, uses: { chats: a.id === 'ag1' ? 3 : 0, automations: 0 }, delegated: false, roles: [] })),
      } })
    }
    const body = req.postDataJSON()
    state.writes.push({ route: 'agent-setup', method: req.method(), confirm: req.headers()['x-localai-confirm'], body })
    const a = state.agents[body.agent]
    const refused = onSetup ? onSetup(body, state) : null
    if (refused) return route.fulfill({ status: refused.status, json: { error: refused.error } })
    const undo = []
    for (const c of body.changes) {
      if (c.op === 'addAddon') { a.has.addon = true; undo.push({ op: 'removeAddon', value: c.value }) }
      if (c.op === 'addSkill') { a.has.skills = [...a.has.skills, c.value]; undo.push({ op: 'removeSkill', value: c.value }) }
      if (c.op === 'appendInstructions') { a.has.instructions = true; undo.push({ op: 'removeInstructions', value: c.value }) }
      if (c.op === 'grant') { a.has.acts = [...a.has.acts, c.value]; undo.push({ op: 'revoke', value: c.value }) }
      if (c.op === 'removeAddon') a.has.addon = false
      if (c.op === 'removeSkill') a.has.skills = a.has.skills.filter(s => s !== c.value)
      if (c.op === 'removeInstructions') a.has.instructions = false
      if (c.op === 'revoke') a.has.acts = a.has.acts.filter(g => g !== c.value)
    }
    a.revision = `${a.revision}+`
    return route.fulfill({ json: { agent: a.id, revision: a.revision, applied: body.changes, undo: { agent: a.id, revision: a.revision, changes: undo }, has: a.has, reconfirm: false } })
  })

  await page.route(/\/api\/chats\/agents(\?.*)?$/, route => {
    const req = route.request()
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      state.created.push(body)
      state.agents.ag3 = { id: 'ag3', name: body.name, instructions: '', model: body.model, revision: 'r1', has: { addon: false, skills: [], instructions: false, acts: [] } }
      return route.fulfill({ status: 201, json: { id: 'ag3', name: body.name } })
    }
    const own = Object.values(state.agents).map(a => ({ id: a.id, name: a.name, instructions: a.instructions, model: a.model, access: { role: 'owner' } }))
    const theirs = shared ? [{ id: 'sh1', name: 'Team helper', access: { role: 'user', owner: 'carol' } }] : []
    return route.fulfill({ json: { agents: [...own, ...theirs] } })
  })

  if (agentsUi) {
    // The add-on's own page: it can ask for the setup and hear that it changed.
    await page.route(`**/api/addons/${ADDON}/assets/${DIGEST}/index.js`, route => route.fulfill({
      contentType: 'text/javascript',
      body: `
        export function createAddon(sdk) {
          const h = sdk.React.createElement
          let changed = 0
          sdk.delegation.onSetupChanged(() => { changed++; document.body.dataset.setupChanged = String(changed) })
          const button = (id, label, run) => h('button', { type: 'button', 'data-testid': id, onClick: run }, label)
          return {
            dispose() {},
            Component: () => h('div', { 'data-testid': 'planner-home' },
              h('h2', null, 'Garden Planner home'),
              button('own-open-setup', 'Set up', () => sdk.delegation.openSetup({ role: 'checker' }).then(r => { document.body.dataset.setupVia = r.via })),
              button('own-open-root', 'Open the add-on', () => sdk.navigation.openApp('/app/addons/${ADDON}'))),
          }
        }`,
    }))
  }
  return state
}
