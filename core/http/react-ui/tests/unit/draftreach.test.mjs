// What the page adds to the reach of a chat that does not exist yet, so that
// it is never shown as safer than it will be (src/utils/draftReach.js).
import test from 'node:test'
import assert from 'node:assert/strict'
import { reachSwitches, withDraftNetwork, withLocked } from '../../src/utils/draftReach.js'

const local = { level: 'local', reasons: [{ code: 'model_local', level: 'local' }, { code: 'shell_offline', level: 'local' }] }

test('a tool the project attaches is not asked about as off', () => {
  const asked = reachSwitches(
    { addons_off: ['mail', 'wiki'], mcp_off: ['search', 'connector:c1', 'connector:c2'], builtins_off: ['web'] },
    { addons: ['mail'], mcp_servers: ['search'], connectors: ['c1'] },
  )
  assert.deepEqual(asked, { addons_off: ['wiki'], mcp_off: ['connector:c2'], builtins_off: ['web'] })
  assert.equal(reachSwitches(null, { addons: ['mail'] }), null)
})

test('a picked network that reaches outside is never shown as local', () => {
  for (const effective of ['registries', 'all']) {
    const out = withDraftNetwork(local, { effective })
    assert.equal(out.level, 'tools')
    assert.equal(out.reasons[0].code, 'shell_network')
    assert.equal(out.reasons[0].detail, effective)
  }
  assert.equal(withDraftNetwork(local, { effective: 'off' }), local)
  // A remote chat stays remote, and a chat without commands is as it was.
  assert.equal(withDraftNetwork({ ...local, level: 'remote' }, { effective: 'all' }).level, 'remote')
  const none = { level: 'local', reasons: [{ code: 'no_tools', level: 'local' }] }
  assert.equal(withDraftNetwork(none, { effective: 'all' }), none)
})

test('a locked switch is marked, so the panel offers no action for it', () => {
  const out = withLocked(
    { level: 'tools', reasons: [{ code: 'mcp_server', subject: 'search' }, { code: 'web' }] },
    { servers: [{ name: 'search', fromProject: true }], builtins: [{ group: 'web' }] },
  )
  assert.equal(out.reasons[0].locked, true)
  assert.equal(out.reasons[1].locked, undefined)
})
