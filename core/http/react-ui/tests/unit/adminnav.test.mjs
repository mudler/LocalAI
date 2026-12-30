// The Administration sidebar: which groups and items a viewer sees, which is
// current, and what the command palette can search. Pure data, no browser.
import test from 'node:test'
import assert from 'node:assert/strict'

const hub = await import('../../src/components/hub/hubConfig.js')
const palette = await import('../../src/components/admin/paletteModel.js')

const auth = (features, extra = {}) => ({ isAdmin: true, authEnabled: true, hasFeature: () => true, features, ...extra })
const view = (features, pathname, search = '', extra) => {
  const { groups, current, owner } = hub.resolveGroups(hub.operateHub, auth(features, extra), { pathname, search })
  return {
    ids: groups.map(e => e.group.id),
    items: Object.fromEntries(groups.map(e => [e.group.id, e.items.map(i => i.path + (i.query ? `?${i.query}` : ''))])),
    current: current && `${current.group.id}:${current.item.path}${current.item.query ? `?${current.item.query}` : ''}`,
    owner: owner?.id,
  }
}

const label = (features) => hub.resolveGroups(hub.operateHub, auth(features), { pathname: '/app/operate', search: '' }).groups.find(e => e.group.id === 'server')?.group.labelKey

test('Overview and Changes come first, and Updates and Activity are not items any more', () => {
  const v = view({ distributed: false }, '/app/changes', '?tab=history')
  assert.equal(v.ids[0], 'landing')
  assert.deepEqual(v.items.landing, ['/app/operate', '/app/changes'])
  assert.equal(v.current, 'landing:/app/changes')
  assert.ok(!Object.values(v.items).flat().some(path => ['/app/updates', '/app/activity'].includes(path)))
})

test('one group for the machine and what runs on it: named Server, or Cluster with Workers and Placement', () => {
  const single = view({ distributed: false, worker_pool: false, chats: true }, '/app/nodes')
  assert.deepEqual(single.items.server, ['/app/nodes', '/app/backends', '/app/gallery-simulator', '/app/failover', '/app/backend-logs', '/app/p2p'])
  assert.equal(single.current, 'server:/app/nodes')
  assert.equal(label({ distributed: false }), 'admin.groups.server')
  const cluster = view({ distributed: true, chats: true }, '/app/nodes')
  assert.deepEqual(cluster.items.server, ['/app/nodes', '/app/scheduling', '/app/backends', '/app/gallery-simulator', '/app/backend-logs', '/app/p2p'])
  assert.equal(label({ distributed: true }), 'admin.groups.cluster')
  for (const id of ['machine', 'cluster', 'runtime']) assert.ok(!single.ids.includes(id) && !cluster.ids.includes(id), id)
})

test('a worker pool keeps its roster of workers on the same route', () => {
  assert.equal(view({ distributed: false, worker_pool: true }, '/app/nodes/add').current, 'server:/app/nodes')
})

test('the failover address is the Placement item on a cluster and a page of its own otherwise', () => {
  assert.equal(view({ distributed: true }, '/app/failover').current, 'server:/app/scheduling')
  assert.equal(view({ distributed: true }, '/app/scheduling/failover').current, 'server:/app/scheduling')
  assert.equal(view({ distributed: false }, '/app/failover').current, 'server:/app/failover')
})

test('Traffic is folded and holds its six pages; its group is the owner on one of them', () => {
  assert.equal(hub.operateHub.groups.find(g => g.id === 'traffic').folded, true)
  assert.equal(hub.operateHub.groups.find(g => g.id === 'traffic').items.length, 6)
  assert.equal(view({}, '/app/operate').owner, 'landing')
  for (const path of ['/app/traffic', '/app/usage', '/app/traffic/models', '/app/traces', '/app/traces/abc', '/app/middleware', '/app/traffic/prometheus']) {
    assert.equal(view({}, path).owner, 'traffic', path)
  }
  // Overview is not lit on a Traffic page, and Traffic overview not on Usage.
  assert.equal(view({}, '/app/traffic/models').current, 'traffic:/app/traffic/models')
  assert.equal(view({}, '/app/usage').current, 'traffic:/app/usage')
  assert.equal(view({}, '/app/traffic').current, 'traffic:/app/traffic')
})

test('Access: users and API keys are two pages', () => {
  const f = { chats: true }
  assert.deepEqual(view(f, '/app/users').items.access, ['/app/users', '/app/api-keys', '/app/chats-admin'])
  assert.equal(view(f, '/app/users').current, 'access:/app/users')
  assert.equal(view(f, '/app/users', '?tab=invites').current, 'access:/app/users')
  assert.equal(view(f, '/app/api-keys').current, 'access:/app/api-keys')
})

test('gates: no sign-in hides Users and API keys, a server without chats hides Chats of all users, a non-admin sees nothing', () => {
  const noAuth = view({ chats: true }, '/app/operate', '', { authEnabled: false })
  assert.deepEqual(noAuth.items.access, ['/app/chats-admin'])
  assert.ok(!view({ chats: false }, '/app/operate').items.access?.includes('/app/chats-admin'))
  const none = view({ chats: true }, '/app/operate', '', { isAdmin: false })
  assert.deepEqual(none.ids, [])
  assert.equal(hub.hubEntryPath(hub.operateHub, auth({}, { isAdmin: false })), null)
  assert.equal(hub.hubEntryPath(hub.operateHub, auth({})), '/app/operate')
})

test('every route of Administration is owned by the hub', () => {
  for (const path of ['/app/operate', '/app/backends', '/app/changes', '/app/updates/backend/x', '/app/settings', '/app/node-backend-logs/a/b', '/app/nodes/add', '/app/nodes/w1', '/app/backend-logs/m', '/app/scheduling/failover']) {
    assert.equal(hub.hubOwnsPath(hub.operateHub, path), true, path)
  }
  assert.equal(hub.hubOwnsPath(hub.operateHub, '/app/models'), false)
  assert.equal(hub.hubOwnsPath(hub.operateHub, '/app/chats'), false)
})

test('palette: pages first, every word must match, a title that starts with the query ranks first', () => {
  const t = key => ({ 'sections.operate': 'Administration', 'admin.groups.cluster': 'Cluster', 'admin.groups.access': 'Access', 'items.users': 'Users', 'items.nodes': 'Workers', 'items.changes': 'Changes', 'items.scheduling': 'Placement', 'items.p2p': 'Sharing' }[key] || key)
  const v = hub.resolveGroups(hub.operateHub, auth({ distributed: true, chats: true }), { pathname: '/app/operate', search: '' })
  const pages = palette.pageEntries(v.groups, t)
  const people = palette.personEntries([{ id: '1', name: 'Chen Wei', email: 'chen@example.com' }, { id: '2', email: 'dana@example.com' }], 'Administration / Access')
  const workers = palette.workerEntries([{ id: 'w1', name: 'worker-a' }], 'Administration / Cluster')
  const settings = palette.settingEntries([{ key: 'watchdog_enabled', group: 'memory', label: 'Watchdog', desc: 'Monitor backends' }], [{ id: 'memory', label: 'Models in memory' }], 'Administration')
  const all = [...pages, ...settings, ...workers, ...people]
  // No query: only the pages.
  assert.ok(palette.rank(all, '').every(e => e.kind === 'page'))
  assert.ok(palette.rank(all, '').length >= 8)
  // A word narrows down and spans kinds, in the order pages, settings, workers, people.
  assert.deepEqual(palette.rank(all, 'worker').map(e => e.kind), ['page', 'worker'])
  assert.equal(palette.rank(all, 'chen')[0].kind, 'person')
  assert.equal(palette.rank(all, 'chen')[0].to, '/app/users?q=chen%40example.com')
  assert.equal(palette.rank(all, 'watch')[0].to, '/app/settings?group=memory')
  assert.equal(workers[0].to, '/app/nodes/w1')
  // Every word must be present.
  assert.equal(palette.rank(all, 'chen dana').length, 0)
  assert.equal(palette.rank(all, 'zzzz').length, 0)
  // The title that starts with the word first: "Users" before "Chats of all users" for "users".
  assert.equal(palette.rank(all, 'users')[0].title, 'Users')
})
