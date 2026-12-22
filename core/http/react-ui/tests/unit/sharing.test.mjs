import test from 'node:test'
import assert from 'node:assert/strict'
import {
  AUDIENCES, KIND_ACCESS, SHARE_KINDS, audienceCount, audienceList, createBody, deviceCards, emptyForm, exposedTools,
  formOf, formProblem, incomingRows, leaseSummary, patchBody, stateTone,
} from '../../src/utils/sharing.js'

test('sharing: every kind has one access and the audiences are the four of the center', () => {
  assert.deepEqual(SHARE_KINDS, ['folder', 'collection', 'agent', 'worker'])
  assert.deepEqual(KIND_ACCESS, { folder: 'read', collection: 'read', agent: 'invoke', worker: 'lend' })
  assert.deepEqual(AUDIENCES, ['all', 'peers', 'groups', 'people'])
  assert.equal(audienceList('all'), null)
  assert.equal(audienceList('groups'), 'groups')
})

test('sharing: a form needs a resource, and an entry for a narrowed audience', () => {
  const f = emptyForm('folder')
  assert.equal(formProblem(f), 'ref')
  f.ref = 'docs'
  assert.equal(formProblem(f), '')
  f.audience = { mode: 'peers', peers: [], groups: [], people: [] }
  assert.equal(formProblem(f), 'audience')
  f.audience.peers = ['p1']
  assert.equal(formProblem(f), '')
  // A worker shares this machine: no resource to choose.
  assert.equal(formProblem(emptyForm('worker')), '')
})

test('sharing: the create body carries only the entries of the chosen audience', () => {
  const f = { ...emptyForm('folder'), ref: ' docs/reports ', name: ' Reports ', audience: { mode: 'groups', peers: ['x'], groups: ['g1'], people: [] } }
  assert.deepEqual(createBody(f), { kind: 'folder', ref: 'docs/reports', audience: { mode: 'groups', groups: ['g1'] }, name: 'Reports' })
  assert.deepEqual(createBody({ ...emptyForm('folder'), ref: 'a' }), { kind: 'folder', ref: 'a', audience: { mode: 'all' } })
})

test('sharing: an agent body names its tools, a worker body its caps', () => {
  const a = { ...emptyForm('agent'), ref: 'ag1', tools: ['addon:notes'] }
  assert.deepEqual(createBody(a).params, { tools: ['addon:notes'] })
  const w = { ...emptyForm('worker'), caps: { max_vram_gb: '12', max_parallel: '' }, autoApprove: true }
  const body = createBody(w)
  assert.equal(body.ref, 'this-machine')
  assert.deepEqual(body.params, { caps: { max_vram_gb: 12, max_parallel: 0 }, auto_approve: true })
})

test('sharing: an existing share fills the edit form, and the patch keeps its kind', () => {
  const share = { id: 's1', kind: 'agent', ref: 'ag1', name: 'Writer', access: 'invoke', audience: { mode: 'peers', peers: ['p1'] }, params: JSON.stringify({ tools: ['mcp:web'] }) }
  const f = formOf(share)
  assert.deepEqual(f.tools, ['mcp:web'])
  assert.deepEqual(f.audience.peers, ['p1'])
  f.name = ''
  assert.deepEqual(patchBody(f, share), { name: 'Writer', audience: { mode: 'peers', peers: ['p1'] }, params: { tools: ['mcp:web'] } })
  assert.equal(audienceCount(share.audience), 1)
  assert.equal(audienceCount({ mode: 'all' }), 0)
})

test('sharing: a device card counts both directions', () => {
  const mine = [
    { id: '1', state: 'active', audience: { mode: 'all' } },
    { id: '2', state: 'active', audience: { mode: 'peers', peers: ['p1'] } },
    { id: '3', state: 'revoked', audience: { mode: 'all' } },
  ]
  const peers = [{ peer_id: 'p1', name: 'Laptop', online: true, shares: [{ id: 'a' }, { id: 'b' }] }, { peer_id: 'p2', online: false, shares: [] }]
  const cards = deviceCards(mine, peers)
  assert.deepEqual(cards.map(c => [c.peer_id, c.out, c.in]), [['p1', 2, 2], ['p2', 1, 0]])
  assert.equal(incomingRows(peers).length, 2)
})

test('sharing: state tones, exposed tools and the lines of a lease', () => {
  assert.equal(stateTone('active'), 'ok')
  assert.equal(stateTone('paused'), 'idle')
  assert.deepEqual(exposedTools({ meta: { tools: [{ id: 'addon:x', name: 'x' }] } }), ['x'])
  assert.deepEqual(exposedTools({}), [])
  assert.deepEqual(leaseSummary({ resources: { gpu: true, vram_gb: 24, cpu_cores: 8, memory_gb: 32 } }).map(r => r.key), ['vram', 'cpu', 'memory'])
})
