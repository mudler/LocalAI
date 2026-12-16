import assert from 'node:assert/strict'
import test from 'node:test'

import { followsSteps, kindOf } from '../../src/components/automations/nodes/registry.js'

const ctx = { catalog: { agents: [{ id: 'ag' }], actions: [{ addon: 'crm', name: 'tag', kind: 'action' }] } }

test('an agent kind keeps a one-step automation only without send, each or ask', () => {
  const { oneStep } = kindOf('agent')
  assert.equal(oneStep({ config: {} }), true)
  for (const step of [{ config: { send: true } }, { config: {}, each: {} }, { config: {}, ask: {} }]) assert.equal(oneStep(step), false)
})

test('an agent kind names its problems and what the trigger saves', () => {
  const agent = kindOf('agent')
  assert.deepEqual(agent.problems({ config: {} }, ctx), [{ code: 'local.no_agent' }])
  assert.deepEqual(agent.problems({ config: { agent: 'gone' } }, ctx), [{ code: 'local.agent_gone' }])
  assert.deepEqual(agent.problems({ config: { agent: 'ag' } }, ctx), [])
  assert.deepEqual(agent.triggerProblems({ config: { instructions: ' ' } }), [{ code: 'local.no_prompt', blocking: true }])
  assert.deepEqual(agent.triggerTask({ config: { agent: 'ag', instructions: ' Reply ' } }), { agentId: 'ag', model: '', prompt: 'Reply' })
})

test('the trigger of a watch makes a reminder, any other an agent step', () => {
  assert.equal(kindOf('agent').fromTrigger({ watch: {} }), null)
  assert.equal(kindOf('remind').fromTrigger({}), null)
  assert.deepEqual(kindOf('remind').fromTrigger({ watch: {} }), {})
})

test('an add-on or agent kind is available only when the catalog has something for it', () => {
  for (const kind of ['agent', 'addon']) {
    assert.equal(kindOf(kind).available(ctx), true)
    assert.equal(kindOf(kind).available({ catalog: { agents: null, actions: [] } }), false)
  }
})

test('an add-on step keeps the grant of a tool the catalog does not list', () => {
  const addon = kindOf('addon')
  const gone = { config: { addon: 'old', tool: 'x' } }
  assert.deepEqual(addon.keptActs(gone, ctx), ['act.addons:old'])
  assert.deepEqual(addon.problems(gone, ctx), [{ code: 'local.no_tool' }])
  assert.deepEqual(addon.fixedInputs({ config: { args: { tag: 'vip' } } }), ['tag'])
  assert.equal(followsSteps('act.send'), true)
  assert.equal(followsSteps('act.addons:crm'), true)
  assert.equal(followsSteps('act.other'), false)
})

test('a kind cleans its config for the server', () => {
  assert.deepEqual(kindOf('agent').clean({ agent: 'ag', model: 'm' }), { agent: 'ag' })
  assert.deepEqual(kindOf('paths').clean({ paths: [{ id: 'a', when: [{ path: ' x ' }, { path: '' }] }] }), { paths: [{ id: 'a', when: [{ path: 'x' }] }] })
})

test('a JSON extractor gives a typed port for each field of its schema and the whole record', () => {
  const step = { config: { model: 'm', schema: [
    { name: 'title', type: 'text', required: true },
    { name: 'type', type: 'text', enum: ['bug', 'feature'] },
    { name: 'steps', type: 'list', items: 'record', fields: [{ name: 'done', type: 'yesno' }] },
  ] } }
  const { takes, gives } = kindOf('extractor').ports(step)
  assert.deepEqual(takes.map((f) => [f.path, f.type]), [['text', 'text']])
  assert.deepEqual(gives.map((f) => [f.path, f.type]), [['title', 'text'], ['type', 'text'], ['steps', 'list'], ['record', 'record']])
  assert.deepEqual(gives[2].fields.map((f) => [f.path, f.type]), [['done', 'yesno']])
  assert.equal(gives[3].fields.length, 3)
})

test('a JSON extractor names the schema problems the server blocks on', () => {
  const { problems } = kindOf('extractor')
  const codes = (schema) => problems({ config: { model: 'm', schema } }).map((p) => p.code)
  assert.deepEqual(codes([{ name: 'a', type: 'text' }]), [])
  assert.deepEqual(codes([{ name: '', type: 'text' }]), ['extractor.unnamed'])
  assert.deepEqual(codes([{ name: 'a', type: 'text' }, { name: 'a', type: 'number' }]), ['extractor.duplicate'])
  assert.deepEqual(codes([{ name: 'a', type: 'text', enum: [] }]), ['extractor.empty_enum'])
  assert.deepEqual(codes([{ name: 'record', type: 'text' }]), ['extractor.reserved'])
  assert.deepEqual(codes([{ name: 'a', type: 'record', fields: [] }]), ['extractor.no_fields'])
  assert.deepEqual(problems({ config: { schema: [] } }).map((p) => p.code), ['extractor.no_model', 'extractor.no_schema'])
})

test('a decision takes any input and gives its answers, the merged json and the details', () => {
  const step = { config: { model: 'm', questions: [
    { id: 'route', type: 'choice', instructions: 'where', options: [{ key: 'bug' }, { key: 'feature' }] },
    { id: 'urgency', type: 'score', instructions: 'how', levels: ['low', 'high'] },
    { id: 'who', type: 'extract', instructions: 'the reporter' },
  ] } }
  const { takes, gives } = kindOf('decision').ports(step)
  assert.deepEqual(takes.map((f) => [f.path, f.type]), [['input', 'any']])
  assert.deepEqual(gives.map((f) => [f.path, f.type]), [['route', 'text'], ['urgency', 'number'], ['who', 'text'], ['json', 'record'], ['details', 'record']])
  assert.deepEqual(gives[4].fields.map((f) => f.path), ['route', 'urgency', 'who'])
  assert.deepEqual(kindOf('decision').problems(step), [])
})

test('a decision names the problems the server blocks on', () => {
  const { problems } = kindOf('decision')
  const q = (extra) => ({ config: { model: 'm', questions: [{ id: 'a', type: 'extract', instructions: 'x', ...extra }] } })
  assert.deepEqual(problems(q({})), [])
  assert.deepEqual(problems(q({ id: 'json' })).map((p) => p.code), ['decision.reserved'])
  assert.deepEqual(problems(q({ type: 'choice', options: [{ key: 'one' }] })).map((p) => p.code), ['decision.few_options'])
  assert.deepEqual(problems(q({ type: 'score', levels: ['low'] })).map((p) => p.code), ['decision.few_levels'])
  assert.deepEqual(problems({ config: { questions: [] } }).map((p) => p.code), ['decision.no_model', 'decision.no_question'])
})
