// Stubbed workflows API and automations catalog, for the specs of the
// automation editor. Every call is recorded in `s.calls` (the state of
// installAgents) so a spec can assert what the page sent.

export const EDITOR_CATALOG = {
  starts: [
    { kind: 'schedule', builtin: true, fields: [{ path: 'time', type: 'time', label: 'Time' }, { path: 'schedule', type: 'text', label: 'Schedule' }] },
    { kind: 'file', builtin: true, fields: [{ path: 'path', type: 'text' }, { path: 'name', type: 'text' }] },
    {
      kind: 'event', addon: 'rooms', addon_title: 'Rooms', type: 'rooms.booking.created', label: 'A room is booked', watchable: true, detect: 'emit',
      fields: [{ path: 'title', type: 'text', label: 'Title', example: 'Standup' }, { path: 'guests', type: 'number', label: 'Guests', example: 3 }],
    },
  ],
  actions: [
    { addon: 'crm', addon_title: 'CRM', name: 'find_contact', description: 'Finds a contact by email.', kind: 'read', inputs: [{ path: 'email', type: 'text', required: true }] },
    { addon: 'crm', addon_title: 'CRM', name: 'tag_contact', description: 'Adds a tag to a contact.', kind: 'action', inputs: [{ path: 'email', type: 'text', required: true }, { path: 'tag', type: 'text' }] },
  ],
  agents: [
    {
      id: 'a1', name: 'research-assistant', description: 'Searches the web and writes short briefs.', addons: ['crm'],
      takes: [{ path: 'title', type: 'text', description: 'What to look into', example: 'Standup' }], gives: [{ path: 'answer', type: 'text' }],
    },
    { id: 'a2', name: 'code-reviewer', description: 'Reviews a change.', addons: [], takes: [], gives: [{ path: 'answer', type: 'text' }] },
  ],
}

const iso = (minutesAgo) => new Date(Date.now() - minutesAgo * 60_000).toISOString()

// A workflow on the room trigger: an agent, then a message to a channel.
export const WORKFLOW = {
  id: 'w1', name: 'Room briefs', enabled: true, version: 3, trigger_id: 't3', keep_details_seconds: 604800, limits: {}, acts: ['act.send'],
  steps: [
    { id: 'start', kind: 'start', x: 0, y: 0, config: {} },
    { id: 'agent1', kind: 'agent', x: 300, y: 0, config: { agent: 'a1', instructions: 'Write a short brief.' } },
    { id: 'send1', kind: 'send', x: 600, y: 0, config: { connection: 'k1', channel: 'C1', text: 'Brief: {answer}' } },
  ],
  links: [
    { from: 'start', field: 'title', to: 'agent1', input: 'title' },
    { from: 'agent1', field: 'answer', to: 'send1', input: 'answer' },
  ],
  problems: [],
}

export const ROOM_TRIGGER = {
  id: 't3', name: 'Room briefs', prompt: 'Runs the steps of this automation.', kind: 'event', source: 'rooms', event_type: 'rooms.booking.created',
  enabled: true, agent_id: '', model: '', summary: 'When a room is booked',
}

export const WORKFLOW_RUNS = {
  w1: [
    { id: 'wr2', workflow_id: 'w1', version: 3, status: 'failed', error: 'the message could not be sent', by_hand: false, created: iso(30), started: iso(30), ended: iso(29) },
    { id: 'wr1', workflow_id: 'w1', version: 3, status: 'done', by_hand: true, created: iso(300), started: iso(300), ended: iso(299) },
  ],
}

export const RUN_DETAILS = {
  wr2: {
    run: WORKFLOW_RUNS.w1[0],
    steps: [
      { step_id: 'start', item: -1, attempt: 0, status: 'done', output: { title: 'Planning' } },
      { step_id: 'agent1', item: -1, attempt: 1, status: 'done', input: { title: 'Planning' }, output: { answer: 'A short brief.' }, chat_id: 'c2' },
      { step_id: 'send1', item: -1, attempt: 1, status: 'failed', error: 'the message could not be sent', input: { answer: 'A short brief.' } },
    ],
  },
  wr1: {
    run: WORKFLOW_RUNS.w1[1],
    steps: [{ step_id: 'start', item: -1, status: 'done' }, { step_id: 'agent1', item: -1, status: 'done' }, { step_id: 'send1', item: -1, status: 'done' }],
  },
}

export const DESTINATIONS = {
  connections: [{
    id: 'k1', kind: 'slack', kind_title: 'Slack', addon: 'slack', name: 'Team chat', enabled: true, can_receive_reports: true, talkback_allowed: true,
    channels: [{ id: 'C1', label: '#rooms' }, { id: 'C2', label: '#general' }],
  }],
}

// approvals maps a step id to { approval, risky } as the server
// check gives them; checkProblems are the problems the check answers.
export async function installWorkflows(page, s, { workflows = [WORKFLOW], runs = WORKFLOW_RUNS, details = RUN_DETAILS, catalog = EDITOR_CATALOG, approvals = {}, checkProblems = [] } = {}) {
  s.workflows = structuredClone(workflows)
  s.approvals = approvals
  s.checkProblems = checkProblems
  const rec = (req) => { const u = new URL(req.url()); s.calls.push({ method: req.method(), url: u.pathname, search: u.search, body: req.postData() ? req.postDataJSON() : null }) }
  await page.route(/\/api\/chats\/automations\/catalog(\?.*)?$/, route => route.fulfill({ json: catalog }))
  await page.route(/\/api\/chats\/automations$/, route => route.fulfill({ json: { automations: [] } }))
  await page.route(/\/api\/chats\/triggers\/sources(\?.*)?$/, route => route.fulfill({
    json: { sources: [{ id: 'rooms', title: 'Rooms', events: [{ type: 'rooms.booking.created', lifecycle: 'created', label: 'A room is booked' }] }] },
  }))
  await page.route(/\/api\/chats\/workflows(\?.*)?$/, route => {
    const req = route.request()
    if (req.method() === 'POST') {
      rec(req)
      const body = req.postDataJSON()
      // As the server: a workflow of a trigger that is on starts on, or is
      // refused with its problems and nothing is stored.
      const on = !!(s.triggers || []).find(t => t.id === body.trigger_id)?.enabled
      if (on && s.checkProblems.length) return route.fulfill({ status: 400, json: { error: { message: 'the workflow has problems' }, problems: s.checkProblems } })
      const w = { id: `w${s.workflows.length + 5}`, enabled: on, version: 1, problems: [], ...body }
      s.workflows.push(w)
      return route.fulfill({ status: 201, json: { workflow: w } })
    }
    return route.fulfill({ json: { workflows: s.workflows } })
  })
  await page.route(/\/api\/chats\/workflows\/runs\/[^/?]+\/events(\?.*)?$/, route => route.fulfill({ status: 200, headers: { 'content-type': 'text/event-stream' }, body: '' }))
  await page.route(/\/api\/chats\/workflows\/runs\/[^/?]+$/, route => {
    const rid = new URL(route.request().url()).pathname.split('/').pop()
    return route.fulfill({ json: details[rid] || { run: { id: rid, status: 'queued', created: iso(0) }, steps: [] } })
  })
  await page.route(/\/api\/chats\/workflows\/[^/?]+\/runs(\?.*)?$/, route => {
    const id = new URL(route.request().url()).pathname.split('/')[4]
    return route.fulfill({ json: { runs: runs[id] || [] } })
  })
  await page.route(/\/api\/chats\/workflows\/[^/?]+\/(enable|disable|run)$/, route => {
    const req = route.request()
    rec(req)
    const parts = new URL(req.url()).pathname.split('/')
    const verb = parts.pop()
    const id = parts.pop()
    const w = s.workflows.find(x => x.id === id)
    if (verb === 'run') return route.fulfill({ status: 202, json: { id: 'wr9', workflow_id: w.id, status: 'queued', created: iso(0) } })
    if (verb === 'enable' && (w.problems || []).length) return route.fulfill({ status: 400, json: { error: { message: 'the workflow has problems' }, problems: w.problems } })
    w.enabled = verb === 'enable'
    return route.fulfill({ status: 204, body: '' })
  })
  await page.route(/\/api\/chats\/workflows\/[^/?]+\/steps\/[^/?]+\/test$/, route => {
    rec(route.request())
    return route.fulfill({ json: { outputs: { answer: 'A test brief.' } } })
  })
  await page.route(/\/api\/chats\/workflows\/[^/?]+$/, route => {
    const req = route.request()
    const id = new URL(req.url()).pathname.split('/').pop()
    const w = s.workflows.find(x => x.id === id)
    if (req.method() === 'GET') return route.fulfill({ json: w })
    rec(req)
    if (req.method() === 'DELETE') { s.workflows = s.workflows.filter(x => x.id !== id); return route.fulfill({ status: 204, body: '' }) }
    Object.assign(w, req.postDataJSON(), { version: w.version + 1 })
    return route.fulfill({ json: { workflow: w } })
  })
  await page.route(/\/api\/chats\/workflows\/check$/, route => {
    const req = route.request()
    rec(req)
    const body = req.postDataJSON()
    const steps = (body.steps || []).map(st => ({ approval: 'none', ...st, ...(s.approvals[st.id] || {}) }))
    return route.fulfill({ json: { ...body, steps, problems: s.checkProblems, approvals_off: false } })
  })
}
