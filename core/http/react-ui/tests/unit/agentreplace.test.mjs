// A short change to a saved agent (add a skill or a collection from the
// Library) must repeat every field that a replace would clear.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { replaceBody } from '../../src/utils/chatAgents.js'

test('agentreplace: the body repeats the plugins, the network and the sandbox profile', () => {
  const agent = {
    id: 'a1', name: 'Ops', description: 'd', instructions: 'i', model: 'm',
    mcp_servers: ['s'], addons: ['x'], collections: [], skills: ['one'],
    plugins: ['in-1'], network: 'registries', sandbox_profile: 'media',
    builtins: ['memory.write'], folders: [{ path: '/Notes', mode: 'read' }],
  }
  assert.deepEqual(replaceBody({ ...agent, skills: ['one', 'two'] }), {
    name: 'Ops', description: 'd', instructions: 'i', model: 'm',
    mcp_servers: ['s'], addons: ['x'], collections: [], skills: ['one', 'two'],
    plugins: ['in-1'], network: 'registries', sandbox_profile: 'media',
  })
})

test('agentreplace: a field the agent does not have stays out, so the server keeps it', () => {
  assert.deepEqual(replaceBody({ name: 'Ops' }), { name: 'Ops' })
})
