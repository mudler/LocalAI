import { ADMIN, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// A made-up add-on, Weekly Digest, and the answers of the place routes, kept as
// the server keeps them: a write changes what the next read says. Two bots and
// neutral names.

const DIGEST_ASSET = 'd'.repeat(64)
export const ADDON = 'digest'
const hours = (n) => new Date(Date.now() - n * 3600_000).toISOString()

const place = (id, over) => ({ id, binding: 'b1', name: id, type: 'channel', state: 'ok', suggested: false, unverified: true, unknown: false, granted: false, ...over })

export const PLACES = [
  place('ops', { suggested: true }),
  place('general', {}),
  place('mine', { name: '', type: 'own', unverified: false }),
  place('dm', { binding: 'b2', name: 'Sam', type: 'direct' }),
  place('lobby', { binding: 'b2', name: '“lobby”', unknown: true }),
  place('dev', { binding: 'b3', state: 'unavailable', reason: 'off' }),
  { id: 'inbox', name: 'LocalAI notifications', type: 'inbox', state: 'ok', suggested: false, unverified: false, unknown: false, granted: false },
]

export const BOTS = [
  { id: 'b1', name: 'Team Bot', kind: 'slack', enabled: true, buttons: true, verification: { state: 'none' }, verified: 1 },
  { id: 'b2', name: 'Home Bot', kind: 'telegram', enabled: true, buttons: true, verification: { state: 'verified' } },
  { id: 'b3', name: 'Lab Bot', kind: 'discord', enabled: false, buttons: true, verification: { state: 'none' } },
]

export const grant = (placeId, over = {}) => {
  const p = PLACES.find((x) => x.id === placeId)
  return {
    place: placeId, ...(p.binding ? { binding: p.binding } : {}), connectionId: `c-${p.binding || 'inbox'}`, destinationId: `d-${placeId}`,
    name: p.name, type: p.type, state: p.state, unverified: p.unverified, answer: 'me', receives: true, ...over,
  }
}
export const LAST_OK = { at: hours(2), ok: true }

export async function mockPlaces(page, { bots = BOTS, places = PLACES, grants = [], issues = [], test = { ok: true, queued: false }, delegation = '', user = ADMIN, ui = false, current, connections = [], channels = [], failPutAfter = Infinity, failGetAfter = Infinity, connectorsFail = false } = {}) {
  const state = { gets: 0, puts: 0, channels: [...channels], writes: [], grants: [...grants], places: places.map((p) => ({ ...p })), bots: bots.map((b) => ({ ...b })), delegation, paired: [] }
  await page.route('**/api/auth/status', (route) => route.fulfill({ json: sessionFor(user, { addons: true, chats: true }) }))
  const addon = { id: ADDON, name: ADDON, title: 'Weekly Digest', description: 'Sends a summary of the week.', icon: undefined }
  const module = ui ? { ui: { entry: `/api/addons/${ADDON}/assets/${DIGEST_ASSET}/ui.js`, css: [], sdk: { min: 2, max: 2 }, pages: ['home'], navigation: ['home'] } } : {}
  await mockAddons(page, {
    apps: [app({ ...addon, ...module, mainPage: `/app/addons/${ADDON}/home`, delegable: ['delegation.get', 'connector.notify'], severalAgents: false })],
    installed: [installedAddon({ ...addon })],
  })
  if (ui) {
    await page.route(new RegExp(`/api/addons/${ADDON}/assets/`), (route) => route.fulfill({
      status: 200, contentType: 'text/javascript',
      body: `export function createAddon(sdk) {
        const h = sdk.React.createElement
        function Home() {
          const [out, setOut] = sdk.React.useState('none')
          return h('section', null,
            h('button', { onClick: () => sdk.delegation.pickPlace(${JSON.stringify({ inbox: true, ...(current ? { current, multiple: true } : {}) })}).then((v) => setOut(JSON.stringify(v))) }, 'Where to send'),
            h('p', { 'data-testid': 'picked' }, out))
        }
        return { components: {}, Component: Home, dispose() {} }
      }`,
    }))
  }
  await page.route('**/v1/models', (route) => route.fulfill({ json: { object: 'list', data: [] } }))
  await page.route(`**/api/addons/${ADDON}/delegation*`, (route) => route.fulfill({
    json: {
      notificationDestinations: true, asks: ['connector.notify'], delegation: state.delegation, binding: connections[0]?.binding || '', model: '',
      bindings: state.bots.map((b) => ({ id: b.id, name: b.name, kind: b.kind, enabled: b.enabled, notifyChat: true, buttons: true, channels: [{ id: 'C1', label: '#general' }] })),
      
      agent: '', agentTools: [], toolsChanged: [], agents: [], toolChoices: [], toolActs: [], delegatedAgents: [], toolNamesShown: false,
      toolCalls: false, conversations: false, inbox: false, connections, places: state.grants.map((g) => g.destinationId), purposes: connections.length ? [{ id: 'results', title: 'Results' }] : [], roles: [],
    },
  }))
  const view = (saved) => ({
    delegation: state.delegation,
    places: state.places.map((p) => ({ ...p, granted: state.grants.some((g) => g.place === p.id) })),
    issues, bindings: state.bots, grants: state.grants, channels: state.channels, ...(saved ? { saved } : {}),
  })
  await page.route(new RegExp(`/api/addons/${ADDON}/places(/[^?]*)?(\\?.*)?$`), async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const method = request.method()
    if (method === 'GET') {
      if (++state.gets > failGetAfter) return route.fulfill({ status: 503, json: { error: { message: 'Places unavailable' } } })
      return route.fulfill({ json: view() })
    }
    const body = request.postDataJSON?.() || {}
    state.writes.push({ method, path: url.pathname, body, confirm: request.headers()['x-localai-confirm'] })
    if (url.pathname.endsWith('/test')) return route.fulfill({ json: typeof test === 'function' ? test(body) : test })
    if (method === 'DELETE' && url.pathname.endsWith('/channels')) {
      state.channels = state.channels.filter((c) => !(c.binding === url.searchParams.get('binding') && c.channel === url.searchParams.get('channel')))
      return route.fulfill({ json: view() })
    }
    if (method === 'DELETE') {
      state.grants = state.grants.filter((g) => !url.pathname.endsWith(g.destinationId))
      return route.fulfill({ json: view() })
    }
    if (++state.puts > failPutAfter) return route.fulfill({ status: 503, json: { error: { message: 'The store is unavailable' } } })
    state.delegation ||= 'dlg_fixture'
    const next = grant(body.place, { answer: body.answer })
    state.grants = [...state.grants.filter((g) => g.place !== body.place), next]
    return route.fulfill({ json: view({ place: body.place, connectionId: next.connectionId, destinationId: next.destinationId }) })
  })
  const connectorList = () => ({ connectors: state.bots.map((b) => ({ id: b.id, name: b.name, kind: b.kind, addon: 'bridge', enabled: b.enabled, paired: b.id === 'b1' ? state.paired : [] })) })
  await page.route('**/api/chats/connectors', (route) => (connectorsFail
    ? route.fulfill({ status: 503, json: { error: { message: 'Connections unavailable' } } })
    : route.fulfill({ json: connectorList() })))
  await page.route('**/api/chats/connectors/*/enable', (route) => {
    state.writes.push({ method: 'POST', path: new URL(route.request().url()).pathname })
    state.bots = state.bots.map((b) => (b.id === 'b3' ? { ...b, enabled: true } : b))
    state.places = state.places.map((p) => (p.binding === 'b3' ? { ...p, state: 'ok', reason: undefined } : p))
    return route.fulfill({ json: {} })
  })
  await page.route('**/api/chats/connectors/*/pairing', (route) => {
    setTimeout(() => { state.paired = [{ sender_id: 'U100', name: 'Robin', me: false, expires_at: new Date(Date.now() + 80 * 864e5).toISOString() }] }, 500)
    return route.fulfill({ json: { code: '482 915', expires: new Date(Date.now() + 600_000).toISOString() } })
  })
  await page.route('**/api/chats/connectors/*/paired/*', (route) => {
    state.paired = state.paired.map((p) => ({ ...p, me: route.request().postDataJSON().me }))
    state.bots = state.bots.map((b) => (b.id === 'b1' ? { ...b, verification: { state: 'verified' } } : b))
    return route.fulfill({ json: { paired: state.paired } })
  })
  return state
}
