import test from 'node:test'
import assert from 'node:assert/strict'
import {
  PIN_CAP, keepIfSame, sidebarPinLinks, effectivePins, pinState, pinSteps, moveOwnPin, tileFromApp, tileFromBuiltin, buildTiles, filterTiles, resolvePins, togglePin, movePin,
} from '../../src/utils/addonTiles.js'
import { allChatsDestination, primaryActive, primaryDestinations, visiblePrimary } from '../../src/utils/navigationModel.js'
import { showFirstRun } from '../../src/components/addons/addonState.js'
import { createPinsApi } from '../../src/utils/pinsApi.js'

const app = (over = {}) => ({
  id: 'notes', title: 'Notes', description: 'Keep notes.', enabled: true, state: 'running',
  mainPage: '/app/addons/notes/home', generation: 1, ...over,
})

test('tileFromApp: a running add-on with a main page opens it', () => {
  const t = tileFromApp(app())
  assert.equal(t.state, 'running')
  assert.equal(t.target, '/app/addons/notes/home')
  assert.equal(t.detailPath, '')
})

test('tileFromApp never targets the main page of a stopped add-on', () => {
  for (const over of [{ enabled: false, state: 'stopped' }, { state: 'starting' }, { state: 'failed' }, { state: 'stopped' }]) {
    const t = tileFromApp(app(over))
    assert.equal(t.state, 'stopped', JSON.stringify(over))
    assert.equal(t.target, '', JSON.stringify(over))
    assert.equal(t.detailPath, '/app/addons/notes')
  }
})

test('tileFromApp: starting and failed carry a status line, stopped does not', () => {
  assert.equal(tileFromApp(app({ state: 'starting' })).statusLine, 'starting')
  assert.equal(tileFromApp(app({ state: 'failed' })).statusLine, 'failed')
  assert.equal(tileFromApp(app({ enabled: false, state: 'stopped' })).statusLine, '')
})

test('tileFromApp: an add-on without a main page has no target and opens the detail view', () => {
  const t = tileFromApp(app({ mainPage: undefined }))
  assert.equal(t.target, '')
  assert.equal(t.detailPath, '/app/addons/notes')
})

test('tileFromApp: the title falls back to the id', () => {
  assert.equal(tileFromApp(app({ title: '' })).title, 'notes')
})

test('buildTiles: built-in first, then apps by id, a built-in id wins', () => {
  // No add-on is built in today (Studio and Talk are packaged add-ons), so the
  // rule is checked with an entry the test makes up.
  const builtin = [{ id: 'guide', titleKey: 'items.guide', icon: 'book', mainPath: '/app/guide' }]
  const tiles = buildTiles([app({ id: 'zed' }), app({ id: 'guide' }), app({ id: 'abc' })], builtin)
  assert.deepEqual(tiles.map(t => t.id), ['guide', 'abc', 'zed'])
  assert.equal(tiles[0].source, 'builtin')
  assert.equal(tiles[0].target, '/app/guide')
})

test('filterTiles matches title and description, case-insensitive', () => {
  const tiles = [tileFromApp(app()), tileFromApp(app({ id: 'x', title: 'Faces', description: 'Who is it' }))]
  const t = (tile) => tile.title
  assert.deepEqual(filterTiles(tiles, 'NOTE', t).map(x => x.id), ['notes'])
  assert.deepEqual(filterTiles(tiles, 'who', t).map(x => x.id), ['x'])
  assert.equal(filterTiles(tiles, '  ', t).length, 2)
})

test('resolvePins keeps the order and hides a pin without a tile', () => {
  const tiles = buildTiles([app({ id: 'a' }), app({ id: 'b' })], [])
  assert.deepEqual(resolvePins(['b', 'gone', 'a'], tiles).map(t => t.id), ['b', 'a'])
})

test('togglePin enforces the cap of eight and asks the user to unpin one', () => {
  const eight = Array.from({ length: PIN_CAP }, (_, i) => `a${i}`)
  assert.deepEqual(togglePin(eight, 'new'), { ids: eight, needsUnpin: true })
  assert.deepEqual(togglePin(['a'], 'b'), { ids: ['a', 'b'], needsUnpin: false })
  assert.deepEqual(togglePin(['a', 'b'], 'a'), { ids: ['b'], needsUnpin: false })
})

test('movePin moves one place and stops at the ends', () => {
  assert.deepEqual(movePin(['a', 'b', 'c'], 'c', -1), ['a', 'c', 'b'])
  assert.deepEqual(movePin(['a', 'b', 'c'], 'a', -1), ['a', 'b', 'c'])
  assert.deepEqual(movePin(['a', 'b', 'c'], 'c', 1), ['a', 'b', 'c'])
})

const user = { isAdmin: false, authEnabled: true, hasFeature: () => false, features: {}, hasBuiltin: false }

test('Settings is not a primary item and Models is an administrator item', () => {
  assert.ok(!primaryDestinations.some(i => i.path === '/app/settings'))
  const admin = visiblePrimary(primaryDestinations, { ...user, isAdmin: true, hasFeature: () => true, hasPages: true })
  assert.equal(admin.length, primaryDestinations.length)
  const member = visiblePrimary(primaryDestinations, { ...user, hasBuiltin: true })
  assert.deepEqual(member.map(i => i.path), ['/app/addons'])
})

test('the pages entry shows only once the user has a page, with the chats and pages features', () => {
  const paths = (ctx) => visiblePrimary(primaryDestinations, ctx).map(i => i.path)
  const both = { ...user, hasFeature: (f) => f === 'chats' || f === 'pages' }
  assert.ok(!paths({ ...both, hasPages: false }).includes('/app/pages'), 'zero pages')
  assert.ok(paths({ ...both, hasPages: true }).includes('/app/pages'), 'one page')
  assert.ok(!paths({ ...user, hasFeature: (f) => f === 'chats', hasPages: true }).includes('/app/pages'), 'no pages feature')
  assert.ok(!paths({ ...user, hasFeature: (f) => f === 'pages', hasPages: true }).includes('/app/pages'), 'no chats feature')
})

test('the files entry shows with the chats feature, like All chats', () => {
  const paths = (ctx) => visiblePrimary(primaryDestinations, ctx).map(i => i.path)
  assert.ok(paths({ ...user, hasFeature: (f) => f === 'chats' }).includes('/app/files'))
  assert.ok(!paths(user).includes('/app/files'))
})

test('Chats is not a primary item: Home starts a chat, and All chats shows only with the chats feature', () => {
  const paths = (a) => visiblePrimary(primaryDestinations, a).map(i => i.path)
  for (const a of [{ ...user, hasFeature: (f) => f === 'chats' }, user, { ...user, isAdmin: true, hasFeature: () => true }]) {
    // Connections is the one chat route in the sidebar; its address is the first tab of the connectors page.
    assert.ok(!paths(a).some(p => p === '/app/chats' || (p.startsWith('/app/chats/') && p !== '/app/chats/connectors')))
  }
  const all = (a) => visiblePrimary([allChatsDestination], a).map(i => i.path)
  assert.equal(allChatsDestination.path, '/app/chats/all')
  assert.deepEqual(all({ ...user, hasFeature: (f) => f === 'chats' }), ['/app/chats/all'])
  assert.deepEqual(all(user), [])
  assert.deepEqual(all({ ...user, isAdmin: true, hasFeature: () => true }), ['/app/chats/all'])
})

test('addons entry shows for a built-in tile even without the addons feature, and hides with neither', () => {
  const paths = (a) => visiblePrimary(primaryDestinations, a).map(i => i.path)
  assert.ok(paths({ ...user, hasBuiltin: true }).includes('/app/addons'))
  assert.ok(paths({ ...user, hasFeature: (f) => f === 'addons' }).includes('/app/addons'))
  assert.ok(!paths(user).includes('/app/addons'))
})

test('pins api: reads and writes arrays, sends JSON, never throws on a malformed body', async () => {
  const calls = []
  const fetchImpl = async (url, init) => {
    calls.push([url, init?.method || 'GET', init?.body])
    if (url.endsWith('/api/addons/builtin')) return { ok: true, json: async () => ({ builtin: [{ id: 'guide' }] }) }
    return { ok: true, json: async () => (init?.method === 'PUT' ? JSON.parse(init.body) : ['guide', 7, null]) }
  }
  const api = createPinsApi({ base: (p) => `/base${p}`, fetchImpl })
  assert.deepEqual(await api.listPins(), ['guide'])
  assert.deepEqual(await api.putPins(['a', 'b']), ['a', 'b'])
  assert.deepEqual(await api.listBuiltin(), [{ id: 'guide' }])
  assert.equal(calls[1][0], '/base/api/addons/pins')
  assert.equal(calls[1][1], 'PUT')
  assert.equal(calls[1][2], '["a","b"]')
})

test('pins api: a failed answer is an error with the status', async () => {
  const api = createPinsApi({ base: (p) => p, fetchImpl: async () => ({ ok: false, status: 503, json: async () => ({}) }) })
  await assert.rejects(() => api.listPins(), (e) => e.status === 503)
})

test('sidebarPinLinks: pinned apps are listed in pin order with their main page', () => {
  const tiles = buildTiles([app({ id: 'notes', title: 'Notes' }), app({ id: 'studio', title: 'Studio', mainPage: '/app/addons/studio/home' })], [])
  const links = sidebarPinLinks(['studio', 'notes'], tiles)
  assert.deepEqual(links.map(l => l.id), ['studio', 'notes'])
  assert.deepEqual(links.map(l => l.title), ['Studio', 'Notes'])
  assert.deepEqual(links.map(l => l.to), ['/app/addons/studio/home', '/app/addons/notes/home'])
  assert.ok(links.every(l => l.stopped === false))
})

test('sidebarPinLinks: nothing is listed when no app is pinned', () => {
  const tiles = buildTiles([app()], [])
  assert.deepEqual(sidebarPinLinks([], tiles), [])
  assert.deepEqual(sidebarPinLinks(undefined, tiles), [])
})

test('sidebarPinLinks: a pin that is not installed is not listed', () => {
  const tiles = buildTiles([app({ id: 'notes' })], [])
  assert.deepEqual(sidebarPinLinks(['gone', 'notes', 'also-gone'], tiles).map(l => l.id), ['notes'])
})

test('sidebarPinLinks: a stopped app opens its detail view and is marked stopped', () => {
  const tiles = buildTiles([app({ enabled: false, state: 'stopped' })], [])
  const [link] = sidebarPinLinks(['notes'], tiles)
  assert.equal(link.to, '/app/addons/notes')
  assert.equal(link.stopped, true)
})

test('the first-run card shows only to an installer when nothing is installed', () => {
  assert.equal(showFirstRun({ apps: [], isAdmin: true }), true)
  assert.equal(showFirstRun({ apps: [app()], isAdmin: true }), false)
  assert.equal(showFirstRun({ apps: [], isAdmin: false }), false)
  assert.equal(showFirstRun({ apps: [], isAdmin: true, canList: false }), false)
})

test('sidebar entries own one route each: Apps on /app/addons, never a hub', async () => {
  const { hubs, hubOwnsPath } = await import('../../src/components/hub/hubConfig.js')
  // The Build hub went to sidebar items; only the legacy Add-ons hub is left of it.
  assert.deepEqual(hubs.map(h => h.id), ['addons', 'operate'])
  const [addons, operate] = hubs
  const auth = { isAdmin: true, authEnabled: true, hasFeature: () => true, features: { addon_navigation: true } }
  for (const p of ['/app/addons', '/app/addons/voice/voice', '/app/addons/notes/home', '/app/build', '/app/collections']) {
    assert.equal(hubOwnsPath(operate, p, auth), false, `Operate owns ${p}`)
  }
  for (const p of ['/app/operate', '/app/settings', '/app/backends', '/app/traces', '/app/nodes']) {
    assert.equal(hubOwnsPath(operate, p, auth), true, `Operate misses ${p}`)
  }
  // The new layout: the drawer is its own page; the legacy hub owns nothing.
  assert.equal(hubOwnsPath(addons, '/app/addons', auth), false)
  assert.equal(hubOwnsPath(addons, '/app/addons', { ...auth, features: {} }), false)
  // Legacy navigation: the Add-ons hub owns the drawer.
  assert.equal(hubOwnsPath(addons, '/app/addons', { ...auth, features: { addon_navigation: false } }), true)
})

test('P2P sits under Swarm whenever P2P is on, and under This machine only with P2P off on a single server', async () => {
  const { operateHub, resolveTabs } = await import('../../src/components/hub/hubConfig.js')
  const auth = features => ({ isAdmin: true, authEnabled: true, hasFeature: () => true, features })
  const at = (features, path) => {
    const { tabs, current } = resolveTabs(operateHub, auth(features), path)
    return { ids: tabs.map(t => t.id), current: current?.id }
  }
  // A single server with P2P on: both tabs, P2P under Swarm, Nodes under This machine.
  let r = at({ distributed: false, worker_pool: false, p2p: true }, '/app/p2p')
  assert.ok(r.ids.includes('machine') && r.ids.includes('cluster'))
  assert.equal(r.current, 'cluster')
  assert.equal(at({ distributed: false, worker_pool: false, p2p: true }, '/app/p2p/settings').current, 'cluster')
  assert.equal(at({ distributed: false, worker_pool: false, p2p: true }, '/app/nodes').current, 'machine')
  // A single server with P2P off: no Cluster group, P2P under This machine.
  r = at({ distributed: false, worker_pool: false, p2p: false }, '/app/p2p')
  assert.ok(!r.ids.includes('cluster'))
  assert.equal(r.current, 'machine')
  // A cluster: Swarm owns everything, P2P on or off.
  for (const p2p of [true, false]) {
    r = at({ distributed: true, worker_pool: false, p2p }, '/app/p2p')
    assert.ok(!r.ids.includes('machine'))
    assert.equal(r.current, 'cluster')
  }
  // Before /api/features answers, neither tab shows P2P: the bar does not jump.
  r = at({}, '/app/operate')
  assert.ok(!r.ids.includes('cluster'))
})

test('the primary items: files, projects, pages, agents, connections, knowledge, skills, models and add-ons', () => {
  assert.deepEqual(primaryDestinations.map(i => i.path), [
    '/app/files', '/app/projects', '/app/pages', '/app/agents', '/app/chats/connectors', '/app/collections', '/app/skills', '/app/models', '/app/addons',
  ])
  // MCP connectors is a tab of Connections, not an item of its own.
  assert.ok(!primaryDestinations.some(i => i.path === '/app/mcp-connectors'))
  assert.equal(primaryDestinations.find(i => i.path === '/app/chats/connectors').labelKey, 'items.connections')
  const all = { isAdmin: true, hasFeature: () => true, hasBuiltin: false, features: {}, hasPages: true }
  assert.equal(visiblePrimary(primaryDestinations, all).length, 9)
  // A server without collections hides Knowledge; a user without chats sees no chat pages.
  // Agents have their own feature: an administrator grants it apart from the chats.
  assert.ok(!visiblePrimary(primaryDestinations, { ...all, features: { collections: false } }).some(i => i.path === '/app/collections'))
  const noChats = visiblePrimary(primaryDestinations, { ...all, hasFeature: f => f !== 'chats' }).map(i => i.path)
  assert.deepEqual(noChats, ['/app/agents', '/app/collections', '/app/models', '/app/addons'])
  // Skills sit right after Knowledge.
  const order = visiblePrimary(primaryDestinations, all).map(i => i.path)
  assert.equal(order[order.indexOf('/app/collections') + 1], '/app/skills')
  const noAgents = visiblePrimary(primaryDestinations, { ...all, hasFeature: f => f !== 'agents' }).map(i => i.path)
  assert.deepEqual(noAgents, ['/app/files', '/app/projects', '/app/pages', '/app/chats/connectors', '/app/collections', '/app/skills', '/app/models', '/app/addons'])
})

test('an item lights up on its own pages: agents own triggers; Connections own both tab routes; skills have their own item', () => {
  const item = (p) => primaryDestinations.find(i => i.path === p)
  for (const p of ['/app/agents', '/app/agents/a1/edit', '/app/triggers/t1']) {
    assert.equal(primaryActive(item('/app/agents'), p), true, p)
  }
  // Agents no longer light up on the connectors page; Connections do, on the accounts and messaging tabs and on the MCP servers route.
  for (const p of ['/app/chats/connectors', '/app/chats/connectors/', '/app/mcp-connectors']) {
    assert.equal(primaryActive(item('/app/agents'), p), false, p)
    assert.equal(primaryActive(item('/app/chats/connectors'), p), true, p)
  }
  assert.equal(primaryActive(item('/app/chats/connectors'), '/app/agents'), false)
  assert.equal(primaryActive(item('/app/chats/connectors'), '/app/chats/all'), false)
  assert.equal(primaryActive(item('/app/agents'), '/app/skills'), false)
  for (const p of ['/app/skills', '/app/skills/new', '/app/skills/edit/user/review']) assert.equal(primaryActive(item('/app/skills'), p), true, p)
  assert.equal(primaryActive(item('/app/collections'), '/app/collections/docs'), true)
  assert.equal(primaryActive(item('/app/agents'), '/app/chats/c1'), false)
})

// ---- Pins for everyone and dismissals ----

const lists = (pinIds = [], globalIds = [], dismissedIds = []) => ({ pinIds, globalIds, dismissedIds })

test('effective pins: admin pins first, then own, once each, without the dismissed admin pins', () => {
  assert.deepEqual(effectivePins(lists(['mine', 'both'], ['both', 'all', 'no'], ['no'])), ['both', 'all', 'mine'])
  // A dismissal hides an admin pin only: an own pin of the same add-on stays.
  assert.deepEqual(effectivePins(lists(['a'], ['a'], ['a'])), ['a'])
  assert.deepEqual(effectivePins(lists([], ['a'], ['a'])), [])
  assert.deepEqual(effectivePins(lists()), [])
})

test('pin state: none, own, admin, dismissed', () => {
  assert.equal(pinState('a', lists()), 'none')
  assert.equal(pinState('a', lists(['a'])), 'own')
  assert.equal(pinState('a', lists([], ['a'])), 'admin')
  assert.equal(pinState('a', lists(['a'], ['a'])), 'admin')
  assert.equal(pinState('a', lists([], ['a'], ['a'])), 'dismissed')
  assert.equal(pinState('a', lists(['a'], ['a'], ['a'])), 'own')
  // A dismissal left from an admin pin that is gone says nothing.
  assert.equal(pinState('a', lists([], [], ['a'])), 'none')
})

test('the Pin button writes what its state says, the dismissal before the own pin', () => {
  assert.deepEqual(pinSteps('a', lists(['b'])), [['pinIds', ['b', 'a']]])
  assert.deepEqual(pinSteps('a', lists(['a', 'b'])), [['pinIds', ['b']]])
  assert.deepEqual(pinSteps('a', lists(['b'], ['a'], ['c'])), [['dismissedIds', ['c', 'a']]])
  assert.deepEqual(pinSteps('a', lists(['a', 'b'], ['a'])), [['dismissedIds', ['a']], ['pinIds', ['b']]])
  assert.deepEqual(pinSteps('a', lists([], ['a'], ['a', 'c'])), [['dismissedIds', ['c']]])
})

test('admin pins do not count against the own cap of eight', () => {
  const eight = Array.from({ length: PIN_CAP }, (_, i) => `a${i}`)
  assert.equal(pinSteps('new', lists(eight)), null)
  assert.deepEqual(pinSteps('new', lists(eight.slice(1), ['x', 'y'])), [['pinIds', [...eight.slice(1), 'new']]])
})

test('moving an own pin skips the pins for everyone, which the person cannot reorder', () => {
  assert.deepEqual(moveOwnPin(lists(['a', 'all', 'b'], ['all']), 'b', -1), ['b', 'all', 'a'])
  assert.deepEqual(moveOwnPin(lists(['a', 'b'], ['all']), 'a', -1), ['a', 'b'])
  assert.deepEqual(moveOwnPin(lists(['a', 'b']), 'a', 1), ['b', 'a'])
})

test('the pins client reads and writes the lists for everyone and the dismissals', async () => {
  const calls = []
  const fetchImpl = async (url, init) => { calls.push([url, init.method || 'GET', init.body]); return { ok: true, json: async () => ['a', 1] } }
  const api = createPinsApi({ base: (p) => p, fetchImpl })
  assert.deepEqual(await api.listGlobal(), ['a'])
  assert.deepEqual(await api.putGlobal(['a']), ['a'])
  assert.deepEqual(await api.listDismissed(), ['a'])
  assert.deepEqual(await api.putDismissed([]), ['a'])
  assert.deepEqual(calls, [
    ['/api/addons/pins/global', 'GET', undefined], ['/api/addons/pins/global', 'PUT', '["a"]'],
    ['/api/addons/pins/dismissed', 'GET', undefined], ['/api/addons/pins/dismissed', 'PUT', '[]'],
  ])
})

test('keepIfSame keeps the identity of a list that did not change', () => {
  const first = sidebarPinLinks(['notes'], buildTiles([app()], []))
  const again = sidebarPinLinks(['notes'], buildTiles([app()], []))
  assert.equal(keepIfSame(first, again), first)
  const changed = sidebarPinLinks(['notes'], buildTiles([app({ state: 'failed' })], []))
  assert.equal(keepIfSame(first, changed), changed)
})
