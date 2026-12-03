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
