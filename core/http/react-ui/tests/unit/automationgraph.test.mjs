import assert from 'node:assert/strict'
import test from 'node:test'

import {
  agentReadsOutside, approvalOf, approvalsSkipped, outsideUnasked, autoLink, connect, docFromTrigger, docFromWorkflow, isSimple, localProblems, neededActs, newAsk, newStepId, tidy, upstreamGives, withReminders, workflowActs, workflowWrite,
} from '../../src/utils/automationGraph.js'
import { draftFromTrigger, startKind, startPorts, triggerBody } from '../../src/utils/automationDraft.js'
import { portsOf } from '../../src/components/automations/nodes/registry.js'
import { placeholders } from '../../src/components/automations/nodes/placeholders.js'

const ctx = {
  catalog: {
    starts: [{ kind: 'event', addon: 'mail', type: 'message', detect: 'watch', fields: [{ path: 'from', type: 'text' }, { path: 'subject', type: 'text' }] }],
    agents: [{ id: 'ag', name: 'Helper', takes: [{ path: 'from', type: 'text', required: true }], gives: [{ path: 'answer', type: 'text' }], addons: [] }],
    actions: [
      { addon: 'crm', name: 'find', kind: 'read', inputs: [{ path: 'email', type: 'text', required: true }] },
      { addon: 'crm', name: 'tag', kind: 'action', inputs: [{ path: 'email', type: 'text' }, { path: 'tag', type: 'text' }] },
    ],
  },
  startFields: [{ path: 'from', type: 'text' }, { path: 'subject', type: 'text' }],
}

test('a one-step trigger is a start and one agent step joined by a then line', () => {
  const doc = docFromTrigger({ agent_id: 'ag', prompt: 'Reply', model: '' })
  assert.deepEqual(doc.steps.map((s) => s.kind), ['start', 'agent'])
  assert.deepEqual(doc.links, [{ from: 'start', to: 'do' }])
  assert.equal(isSimple(doc), true)
  assert.equal(docFromTrigger({ watch: {} }).steps[1].kind, 'remind')
})

test('a step with a field line or a second step is no longer one-step', () => {
  const doc = docFromTrigger({ agent_id: 'ag', prompt: 'Reply' })
  assert.equal(isSimple(connect(doc, { from: 'start', field: 'from', to: 'do', input: 'from' }).doc), false)
  const more = { ...doc, steps: [...doc.steps, { id: 'inbox1', kind: 'inbox', x: 600, y: 0, config: { title: 'x' } }] }
  assert.equal(isSimple(more), false)
})

test('connect refuses a loop, a line into the start and a second line into one input', () => {
  let doc = docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, { id: 'a', kind: 'agent', config: { agent: 'ag' } }, { id: 'b', kind: 'inbox', config: { title: '{from}' } }], links: [] })
  doc = connect(doc, { from: 'start', to: 'a' }).doc
  doc = connect(doc, { from: 'a', to: 'b' }).doc
  assert.equal(connect(doc, { from: 'b', to: 'a' }).error, 'loop')
  assert.equal(connect(doc, { from: 'a', to: 'start' }).error, 'start')
  assert.equal(connect(doc, { from: 'a', to: 'b' }).error, 'same')
  doc = connect(doc, { from: 'start', field: 'from', to: 'b', input: 'from' }).doc
  doc = connect(doc, { from: 'a', field: 'answer', to: 'b', input: 'from' }).doc
  assert.deepEqual(doc.links.filter((l) => l.input === 'from').map((l) => l.from), ['a'], 'an input takes one line')
})

test('ports come from the catalog and the {name} placeholders', () => {
  assert.deepEqual(placeholders('Hi {name}, {name} and {kind}', '{ not one }'), ['name', 'kind'])
  const agent = portsOf({ kind: 'agent', config: { agent: 'ag', instructions: 'About {subject}' } }, ctx)
  assert.deepEqual(agent.takes.map((f) => f.path), ['from', 'subject'])
  assert.deepEqual(agent.gives.map((f) => f.path), ['answer'])
  const tool = portsOf({ kind: 'addon', config: { addon: 'crm', tool: 'tag', args: { tag: 'vip' } } }, ctx)
  assert.deepEqual(tool.takes.map((f) => f.path), ['email'], 'a fixed argument is no input')
  const paths = portsOf({ kind: 'paths', config: { paths: [{ id: 'a', when: [{ path: 'contact.email', op: 'exists' }] }], else: true } }, ctx)
  assert.deepEqual(paths.takes, [{ path: 'contact', type: 'any' }], 'read by its fields: a record or a list of them')
  assert.deepEqual(paths.gives.map((f) => f.path), ['a', 'else'])
})

test('a new paths condition joins its field from the nearest step before it', () => {
  let doc = docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, { id: 'p', kind: 'paths', config: { paths: [{ id: 'a', when: [{ path: 'subject', op: 'contains', value: 'x' }] }] } }], links: [{ from: 'start', to: 'p' }] })
  doc = autoLink(doc, 'p', ctx)
  assert.ok(doc.links.some((l) => l.from === 'start' && l.field === 'subject' && l.input === 'subject'))
  assert.deepEqual(upstreamGives(doc, 'p', ctx).map((g) => g.field.path), ['from', 'subject'])
})

test('local problems name an unconnected step and an input with no line', () => {
  const doc = docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, { id: 'a', kind: 'agent', config: { agent: 'ag' } }], links: [] })
  const codes = localProblems(doc, ctx).map((p) => p.code)
  assert.deepEqual(codes, ['local.unconnected', 'local.input_unlinked'])
})

test('a workflow write leaves out the reminders, drops the model and adds the acts its steps need', () => {
  const doc = withReminders(docFromWorkflow({
    steps: [{ id: 'start', kind: 'start' }, { id: 'a', kind: 'agent', config: { agent: 'ag', send: true, model: 'm' } }, { id: 't', kind: 'addon', config: { addon: 'crm', tool: 'tag', args: {} } }],
    links: [{ from: 'start', to: 'a' }, { from: 'a', to: 't' }],
  }))
  assert.ok(doc.steps.some((s) => s.kind === 'remind'))
  const body = workflowWrite(doc, { name: 'W', limits: {}, acts: [], keep_details_seconds: 0 }, ctx)
  assert.deepEqual(body.steps.map((s) => s.id), ['start', 'a', 't'])
  assert.equal(body.links.length, 2)
  assert.equal(body.steps[1].config.model, undefined)
  assert.deepEqual(body.acts, ['act.addons:crm', 'act.send'])
  assert.deepEqual(neededActs({ steps: [{ id: 'f', kind: 'addon', config: { addon: 'crm', tool: 'find' } }], links: [] }, ctx), [])
})

test('tidy lays the steps out in columns by depth', () => {
  const doc = tidy(docFromWorkflow({ steps: [{ id: 'start', kind: 'start', x: 500, y: 500 }, { id: 'a', kind: 'inbox', x: 0, y: 0 }], links: [{ from: 'start', to: 'a' }] }))
  assert.deepEqual(doc.steps.map((s) => [s.x, s.y]), [[0, 0], [312, 0]])
  assert.equal(newStepId(doc, 'inbox'), 'inbox1')
})

test('a stored webhook becomes a draft and saves back with its fields and sender', () => {
  const tr = {
    id: 't', name: 'Bookings', kind: 'event', source: 'booking-site', event_type: 'created', enabled: true, prompt: 'Handle it',
    fields: [{ path: 'kind', type: 'text', required: true }, { path: 'contact.email', type: 'text' }],
    conditions: [{ path: 'kind', op: 'is', value: 'room' }], matches: ['guests=2'],
  }
  assert.equal(startKind(tr, ctx.catalog.starts), 'webhook')
  const d = draftFromTrigger(tr, ctx.catalog.starts)
  assert.deepEqual(d.conditions.map((c) => [c.path, c.op, c.value]), [['kind', 'is', 'room'], ['guests', 'is', '2']])
  assert.deepEqual(startPorts(d, ctx.catalog.starts).map((f) => [f.path, f.type]), [['kind', 'text'], ['contact', 'record']])
  const body = triggerBody(d, { does: 'ask', name: 'Bookings', prompt: 'Handle it', fields: d.data.fields, delivery: null })
  assert.equal(body.source, 'booking-site')
  assert.equal(body.event_type, 'created')
  assert.equal(body.fields.length, 2)
  assert.equal(body.secret, undefined, 'an edit never sends a secret')
})

test('a stored watch stays a watch of its add-on', () => {
  const tr = { id: 'w', name: 'Calendar', kind: 'event', source: 'mail', watch: { offset_minutes: -15, types: ['message'] }, enabled: true, prompt: 'Remind me' }
  const d = draftFromTrigger(tr, ctx.catalog.starts)
  assert.equal(d.kind, 'changes')
  assert.equal(d.does, 'remind')
  const body = triggerBody(d, { does: 'remind', name: 'Calendar', prompt: 'Remind me', fields: [], delivery: null })
  assert.equal(body.source, 'mail')
  assert.equal(body.watch.offset_minutes, -15)
  assert.deepEqual(body.watch.types, ['message'])
})

test('approvals are opt-in: the server check says what a step can do, and an ask starts from safe defaults', () => {
  const approvals = { t: { state: 'none', risky: true }, a: { state: 'asks', risky: true }, n: { state: 'none', risky: false }, off: { state: 'skipped', risky: true } }
  assert.deepEqual(approvalOf({ id: 't', kind: 'addon' }, approvals), { state: 'none', risky: true, skipped: false, show: true }, 'a step that can send or delete offers the approval, off')
  assert.deepEqual(approvalOf({ id: 'a', kind: 'addon', ask: newAsk() }, approvals), { state: 'asks', risky: true, skipped: false, show: true })
  assert.deepEqual(approvalOf({ id: 'n', kind: 'inbox' }, approvals), { state: 'none', risky: false, skipped: false, show: false })
  assert.equal(approvalOf({ id: 'n', kind: 'inbox', ask: newAsk() }, approvals).show, true, 'a step that asks keeps its settings in view')
  assert.deepEqual(approvalOf({ id: 'off', kind: 'addon', ask: newAsk() }, approvals), { state: 'skipped', risky: true, skipped: true, show: true })
  assert.equal(approvalOf({ id: 'off', kind: 'addon' }, approvals).skipped, false, 'the switch says nothing of a step whose approval is off')
  assert.deepEqual(approvalOf({ id: 'new', kind: 'addon' }, approvals), { state: '', risky: false, skipped: false, show: false }, 'a step the server has not seen yet')
  assert.equal(outsideUnasked({ id: 't' }, approvals, true), true, 'it can send or delete, reads outside text and does not ask')
  assert.equal(outsideUnasked({ id: 't' }, approvals, false), false)
  assert.equal(outsideUnasked({ id: 'a', ask: newAsk() }, approvals, true), false)
  assert.equal(outsideUnasked({ id: 'n' }, approvals, true), false)
  const ask = newAsk()
  assert.deepEqual(ask, { who: ['owner'], wait_seconds: 14400, if_no_answer: 'skip', message: '', can_edit: true })
})

test('an agent step keeps the add-on grants it was given for its own add-ons', () => {
  const c = {
    catalog: {
      agents: [{ id: 'mailer', addons: ['mail'] }, { id: 'ag', addons: ['notes'] }],
      actions: [{ addon: 'mail', name: 'search', kind: 'read', inputs: [] }],
    },
  }
  const doc = docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, { id: 'a', kind: 'agent', config: { agent: 'mailer' } }], links: [{ from: 'start', to: 'a' }] })
  assert.deepEqual(workflowActs(doc, ['act.addons:mail', 'act.addons:crm', 'act.files'], c), ['act.addons:mail', 'act.files'],
    'the grant of an add-on the agent uses stays; one no step uses goes')
  const other = { ...doc, steps: doc.steps.map((s) => (s.id === 'a' ? { ...s, config: { agent: 'ag' } } : s)) }
  assert.deepEqual(workflowActs(other, ['act.addons:mail'], c), [], 'an agent without that add-on drops it')
  const c2 = { catalog: { ...c.catalog, agents: [] } }
  assert.deepEqual(workflowActs(doc, ['act.addons:mail'], c2), ['act.addons:mail'], 'an agent the catalog does not list keeps its grants')
})

test('an agent step reads outside content when its start or one of its add-on tools does', () => {
  const c = {
    catalog: {
      agents: [{ id: 'ag', addons: ['notes'] }, { id: 'mailer', addons: ['mail'] }],
      actions: [
        { addon: 'notes', name: 'add', kind: 'create', effects: ['changes'], output: [{ path: 'id', type: 'text' }], inputs: [] },
        { addon: 'notes', name: 'list', kind: 'read', effects: ['reads_own'], inputs: [] },
        { addon: 'mail', name: 'search', kind: 'read', inputs: [] },
      ],
    },
  }
  assert.deepEqual(portsOf({ id: 's', kind: 'addon', config: { addon: 'notes', tool: 'add' } }, c).gives[0].fields, [{ path: 'id', type: 'text' }])
  const agent = (id) => ({ id: 'a', kind: 'agent', config: { agent: id } })
  assert.equal(agentReadsOutside(agent('ag'), c, false), false, 'notes reads only its own content')
  assert.equal(agentReadsOutside(agent('mailer'), c, false), true, 'a read tool that says nothing counts as outside')
  assert.equal(agentReadsOutside(agent('ag'), c, true), true, 'an outside start always counts')
})

test('the retry and item pickers offer what the server accepts', async () => {
  const { retryChoices, eachCap } = await import('../../src/components/automations/editor/bits.js')
  assert.deepEqual(retryChoices({ limits: { max_retries: 3, each_cap: 50 } }), [0, 1, 2, 3])
  assert.deepEqual(retryChoices({}), [0, 1, 2, 3], 'an old server without limits: the engine maximum')
  assert.equal(eachCap({ limits: { max_retries: 3, each_cap: 20 } }), 20)
  assert.equal(eachCap(null), 50)
})

test('a field can be picked whole or by any field inside it, a field of list items as a list', async () => {
  const { fieldChoices, resolveField } = await import('../../src/utils/automationGraph.js')
  const message = { path: 'message', type: 'record', fields: [
    { path: 'subject', type: 'text' },
    { path: 'from', type: 'record', fields: [{ path: 'name', type: 'text' }, { path: 'address', type: 'text' }] },
    { path: 'to', type: 'list', items: 'record', fields: [{ path: 'address', type: 'text' }] },
  ] }
  const got = fieldChoices(message).map((f) => `${f.path}:${f.type}${f.items ? `/${f.items}` : ''}`)
  assert.deepEqual(got, ['message:record', 'message.subject:text', 'message.from:record', 'message.from.name:text',
    'message.from.address:text', 'message.to:list/record', 'message.to.address:list/text'])
  assert.equal(resolveField([message], 'message.to.address').type, 'list')
  assert.equal(resolveField([message], 'message.nope'), null, 'a record that declares its fields has no others')
  assert.equal(resolveField([{ path: 'result', type: 'record' }], 'result.sender.address').type, 'any', 'an output that declares nothing takes any path')
})

test('a paths condition on a field inside a value takes any value, so a list of records fits', async () => {
  const { pathInputs } = await import('../../src/components/automations/nodes/paths/model.js')
  assert.deepEqual(pathInputs({ paths: [{ id: 'a', when: [{ path: 'people.address', type: 'list', op: 'contains', value: '@' }, { path: 'size', type: 'number', op: 'gt', value: '1' }] }] }),
    [{ path: 'people', type: 'any' }, { path: 'size', type: 'number' }])
})

test('an add-on argument of fixed text with {placeholders} takes each placeholder as an input', async () => {
  const addon = (await import('../../src/components/automations/nodes/addon/model.js')).default
  const ctx = { catalog: { actions: [{ addon: 'notes', name: 'create', kind: 'write', inputs: [{ path: 'title', type: 'text' }, { path: 'body', type: 'text' }] }] } }
  const step = { id: 'a1', kind: 'addon', config: { addon: 'notes', tool: 'create', args: { title: 'Mail from {sender}' } } }
  assert.deepEqual(addon.ports(step, ctx).takes.map((f) => f.path), ['body', 'sender'])
})

test('a test run of a step that declares no fields shows its fields to pick, with examples', async () => {
  const { withSample, fieldChoices } = await import('../../src/utils/automationGraph.js')
  const result = { path: 'result', type: 'record' }
  const f = withSample(result, { total: 2, messages: [{ id: '1', from: { address: 'sam@example.com' } }] })
  const got = fieldChoices(f).map((c) => `${c.path}:${c.type}${c.items ? `/${c.items}` : ''}`)
  assert.deepEqual(got, ['result:record', 'result.total:number', 'result.messages:list/record', 'result.messages.id:list/text',
    'result.messages.from:list/record', 'result.messages.from.address:list/text'])
  assert.equal(fieldChoices(f).find((c) => c.path === 'result.messages.from.address').example, 'sam@example.com')
  assert.equal(withSample({ path: 'x', type: 'record', fields: [{ path: 'a', type: 'text' }] }, { b: 1 }).fields.length, 1, 'declared fields win')
})

test('a filter step takes its list, or the fields its conditions read, and gives the kept items or what came in', async () => {
  const filter = (await import('../../src/components/automations/nodes/filter/model.js')).default
  const items = filter.ports({ config: { items: 'result.messages', when: [{ path: 'from.address', op: 'exists' }] } })
  assert.deepEqual(items.takes, [{ path: 'result', type: 'any' }])
  assert.deepEqual(items.gives.map((f) => `${f.path}:${f.type}`), ['items:list', 'count:number'])
  const plain = filter.ports({ config: { when: [{ path: 'message.from.address', op: 'is', value: 'a' }] } })
  assert.deepEqual(plain.takes, [{ path: 'message', type: 'any' }])
  assert.deepEqual(plain.gives.map((f) => f.path), ['passed'])
  assert.deepEqual(filter.clean({ items: '', when: [{ path: ' x ', op: 'exists' }, { path: '', op: 'is' }] }), { when: [{ path: 'x', op: 'exists' }] })
})

test('fields an event declares under one name join a condition on that name, as one record', async () => {
  const { resolveField } = await import('../../src/utils/automationGraph.js')
  const gives = [{ path: 'message.id', type: 'text' }, { path: 'message.from', type: 'record', fields: [{ path: 'address', type: 'text' }] }]
  const rec = resolveField(gives, 'message')
  assert.equal(rec.type, 'record')
  assert.deepEqual(rec.fields.map((f) => f.path), ['id', 'from'])
  assert.equal(resolveField(gives, 'message.from.address').type, 'text')
  const mail = { startFields: gives, catalog: { actions: [], agents: [] } }
  let doc = docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, { id: 'f', kind: 'filter', config: { when: [{ path: 'message.from.address', op: 'contains', value: '@example.com' }] } }], links: [{ from: 'start', to: 'f' }] })
  doc = autoLink(doc, 'f', mail)
  assert.ok(doc.links.some((l) => l.from === 'start' && l.field === 'message' && l.input === 'message'), JSON.stringify(doc.links))
})

test('workflowWrite sends the project of the workflow, and none when it has none', () => {
  const doc = docFromWorkflow({ steps: [], links: [] })
  const ctx = { catalog: { actions: [] }, approvals: {} }
  assert.equal(workflowWrite(doc, { name: 'W', project_id: 'p1', limits: {}, acts: [] }, ctx).project_id, 'p1')
  assert.equal(workflowWrite(doc, { name: 'W', project_id: '', limits: {}, acts: [] }, ctx).project_id, undefined)
})

test('approvalsSkipped counts the steps that would ask, while the approvals are off', () => {
  assert.equal(approvalsSkipped(null), 0)
  assert.equal(approvalsSkipped({ steps: [{ id: 'a', approval: 'asks' }, { id: 'b' }] }), 0)
  assert.equal(approvalsSkipped({ steps: [{ id: 'a', approval: 'skipped' }, { id: 'b', approval: 'skipped' }, { id: 'c', approval: 'none' }] }), 2)
  assert.equal(approvalOf({ id: 'a', ask: {} }, { a: { state: 'skipped' } }).skipped, true)
  assert.equal(approvalOf({ id: 'a' }, { a: { state: 'skipped' } }).skipped, false, 'only a step whose approval is on')
  assert.equal(approvalOf({ id: 'a', ask: {} }, { a: { state: 'asks' } }).skipped, false)
})

test('a saved webhook keeps the condition settings the editor does not show', () => {
  const tr = { id: 'h', name: 'Hook', kind: 'event', source: 'webhook', fields: [{ path: 'tags', type: 'list' }], conditions: [
    { path: 'tags', type: 'list', items: 'text', op: 'contains', value: 'vip', every: true },
    { path: 'lines', type: 'list', op: 'count', cmp: 'ge', value: '3' },
  ] }
  const d = draftFromTrigger(tr, [])
  const body = triggerBody(d, { does: 'ask', name: 'Hook', prompt: 'p', fields: [], delivery: null })
  assert.deepEqual(JSON.parse(JSON.stringify(body.conditions)), tr.conditions)
})

test('a field of the plan or the gap that is cleared in Advanced settings is sent as cleared', () => {
  const tr = { id: 't', name: 'Files', kind: 'file', folder: '/In', min_gap_seconds: 300, plan: { reads: 'Mail', writes: 'data/out.json', widget: 'w1' } }
  const d = draftFromTrigger(tr, [])
  const kept = triggerBody(d, { does: 'ask', name: 'Files', prompt: 'p', fields: [], delivery: null })
  assert.equal(kept.clear, undefined, 'nothing cleared, nothing named')
  assert.deepEqual(kept.plan, { reads: 'Mail', writes: 'data/out.json', widget: 'w1' })
  const body = triggerBody({ ...d, reads: '', widget: ' ', gap: '' }, { does: 'ask', name: 'Files', prompt: 'p', fields: [], delivery: null })
  assert.deepEqual(body.clear, ['reads', 'widget', 'min_gap_seconds'])
  assert.deepEqual(JSON.parse(JSON.stringify(body.plan)), { writes: 'data/out.json' })
  const sched = triggerBody({ ...draftFromTrigger({ id: 's', name: 'S', kind: 'schedule', schedule: 'daily 08:00' }, []) }, { does: 'ask', name: 'S', prompt: 'p', fields: [], delivery: null })
  assert.deepEqual(sched.clear, ['reads', 'writes', 'widget'], 'a schedule has no gap to clear')
})
