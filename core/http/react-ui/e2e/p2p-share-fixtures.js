// Fixtures for Swarm, P2P, "Devices and invites", the Share dialog and the
// invite step of "connect a remote". Plain data, plus one function that
// answers every P2P call those screens make, so a spec says only what is
// different about its case.
//
// Pure of Playwright imports so a script that is not a test can use it too.

export const SERVER_PEER = '12D3KooWRk4eHq7vN2cYpTzS8mFJuX3aWbLdQe5Gh6iKoPzXk9'
export const DEVICE_PEER = '12D3KooWLp7mQe3Vx2cYpTzS8mFJuX3aWbLdQe5Gh6iKo2Qd'
export const REMOTE_PEER = '12D3KooWBn9sPqT4vX2mHcR8yLdQe5Gh6iKoPzWa7Ha'
export const RELAY_ADDR = `/dns4/relay.example.org/udp/4001/quic-v1/p2p/${SERVER_PEER}`

const ago = ms => new Date(Date.now() - ms).toISOString()
const inSec = s => new Date(Date.now() + s * 1000).toISOString()

// The models of the server, as GET /api/models/capabilities lists them.
export const SHARE_MODELS = ['llama-3.2-3b', 'qwen3-8b', 'gemma-3-4b', 'mistral-7b']

export function p2pStatus(mode = 'share', over = {}) {
  return {
    mode, enabled: mode !== 'off', running: mode !== 'off', peer_id: mode === 'off' ? undefined : SERVER_PEER,
    addrs: [], reachability: 'private', public_dht: { on: true, peers: 12 }, reservations: [],
    relay_service: { running: mode === 'share' }, pending_invites: 0, devices: 0, ...over,
  }
}

export function pendingInviteRows() {
  return [
    { id: 'inv-1', kind: 'device', label: "Alex's laptop", created_at: ago(20_000), created_by: 'u1', expires_at: inSec(582), status: 'pending', relay_pass: 'relay.example.org' },
    { id: 'inv-2', kind: 'remote', label: 'Branch LocalAI', created_at: ago(300_000), created_by: 'u1', expires_at: inSec(250), status: 'pending', all_models: true },
    { id: 'inv-3', kind: 'remote', label: 'Lab LocalAI', created_at: ago(120_000), created_by: 'u1', expires_at: inSec(400), status: 'pending', models: ['llama-3.2-3b', 'qwen3-8b'] },
    { id: 'inv-old', kind: 'device', label: 'Used one', created_at: ago(900_000), created_by: 'u1', expires_at: inSec(100), status: 'used', device_id: 'd-1' },
  ]
}

export function deviceRows() {
  return [
    { id: 'd-1', kind: 'device', label: "Alex's laptop", peer_id: DEVICE_PEER, created_at: ago(3_600_000), last_seen_at: ago(120_000), status: 'active', online: true, path: { kind: 'direct', limited: false, rtt_ms: 12 } },
    { id: 'd-2', kind: 'remote', label: 'Branch LocalAI', peer_id: REMOTE_PEER, created_at: ago(7_200_000), last_seen_at: ago(3_600_000), status: 'active', online: true, all_models: true, path: { kind: 'hole_punched', limited: false } },
    { id: 'd-6', kind: 'remote', label: 'Lab LocalAI', peer_id: '12D3KooWMm4sPqT4vX2mHcR8yLdQe5Gh6iKoPzWb8Jc', created_at: ago(5_000_000), last_seen_at: ago(600_000), status: 'active', online: true, models: ['llama-3.2-3b', 'qwen3-8b'], path: { kind: 'direct', limited: false } },
    { id: 'd-3', kind: 'device', label: "Sam's phone", peer_id: '12D3KooWQx8tR2vN6mHcR8yLdQe5Gh6iKoPzTz1', created_at: ago(9_000_000), last_seen_at: ago(300_000), status: 'active', online: true, path: { kind: 'relayed', relay_label: 'relay.example.org', limited: true, limit_bytes: 131072, limit_seconds: 120 } },
    { id: 'd-4', kind: 'device', label: 'Old tablet', peer_id: '12D3KooWTt5rN6mHcR8yLdQe5Gh6iKoPz5Rb', created_at: ago(900_000_000), last_seen_at: ago(259_200_000), status: 'active', online: false, path: { kind: 'none' } },
    { id: 'd-5', kind: 'device', label: 'Lost phone', peer_id: '12D3KooWZz9rN6mHcR8yLdQe5Gh6iKoPz7Kq', created_at: ago(900_000_000), status: 'revoked', online: false, path: { kind: 'none' } },
  ]
}

// The answer of a mint: a link with a relay pass by default.
export function mintAnswer(body, over = {}) {
  const expires = Math.floor(Date.now() / 1000) + (body.ttl_seconds || 600)
  const pass = over.relay?.pass ?? true
  const relay = over.relay ? Boolean(over.relay.id) : true
  const link = `localai://pair?v=1&k=${body.kind}&p=${SERVER_PEER}&c=K7QF29MXAB&e=${expires}&n=${encodeURIComponent(body.label || '')}` +
    `${relay ? `&r=${encodeURIComponent(RELAY_ADDR)}` : ''}${pass ? '&x=7HC2KQ9W' : ''}`
  return {
    id: 'inv-new', link, kind: body.kind, expires_at: new Date(expires * 1000).toISOString(), qr: ['device', 'remote'].includes(body.kind),
    relay: { id: 'r1', label: 'relay.example.org', pass: true, open: false }, warnings: [], ...over,
  }
}

// Answers every /api/p2p call. `mint` replaces the answer of a mint (an
// object merged into mintAnswer, or a function of the body). `redeemAfter`
// turns the minted invite into a used one after that many invite reads, as
// when the device redeems it while the dialog waits.
export async function mockP2PShare(page, { mode = 'share', status = {}, invites = pendingInviteRows(), devices = deviceRows(), mint = {}, models = SHARE_MODELS, redeemAfter = 0, phrase = 'amber canal dune echo', fail = {} } = {}) {
  const state = { invites: invites.map(i => structuredClone(i)), devices: devices.map(d => structuredClone(d)), calls: [], reads: 0 }
  await page.route('**/api/models/capabilities', route => route.fulfill({ json: { data: models.map(id => ({ id, capabilities: ['FLAG_CHAT'] })) } }))
  await page.route('**/api/p2p/status', route => route.fulfill({ json: p2pStatus(mode, status) }))
  // The folder shares, offered and received: none, unless a spec says otherwise.
  await page.route('**/api/p2p/shares', route => route.fulfill({ json: { shares: [] } }))
  await page.route('**/api/p2p/shares/remote', route => route.fulfill({ json: { peers: [], mounts: [] } }))
  await page.route(/\/api\/p2p\/(invites|devices)(\/[^?]*)?(\?.*)?$/, async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace(/^.*\/api\/p2p/, '')
    const method = req.method()
    let body = null
    try { body = req.postDataJSON() } catch { body = null }
    state.calls.push({ method, path, body })
    const forced = fail[`${method} ${path}`]
    if (forced) return route.fulfill({ status: forced.status, json: { error: { message: forced.message || 'failed', code: forced.status, type: forced.type || 'p2p_error' } } })
    if (mode !== 'share') return route.fulfill({ status: 409, json: { error: { message: `P2P mode is "${mode}"` } } })
    if (path === '/invites' && method === 'POST') {
      const answer = typeof mint === 'function' ? mint(body) : mintAnswer(body, mint)
      state.invites.push({ id: answer.id, kind: body.kind, label: body.label, created_at: new Date().toISOString(), created_by: 'u1', expires_at: answer.expires_at, status: 'pending', relay_pass: answer.relay?.pass ? answer.relay.label : undefined, models: body.models, all_models: body.all_models })
      return route.fulfill({ status: 201, json: answer })
    }
    if (path === '/invites' && method === 'GET') {
      state.reads++
      const fresh = state.invites.find(i => i.id === 'inv-new')
      if (fresh && redeemAfter > 0 && state.reads >= redeemAfter && fresh.status === 'pending') {
        Object.assign(fresh, { status: 'used', device_id: 'd-new', device_peer_id: DEVICE_PEER, phrase })
        state.devices.push({ id: 'd-new', kind: fresh.kind, label: fresh.label, peer_id: DEVICE_PEER, created_at: new Date().toISOString(), last_seen_at: new Date().toISOString(), status: 'active', online: true, models: fresh.models, all_models: fresh.all_models, path: { kind: 'direct', rtt_ms: 12 } })
      }
      return route.fulfill({ json: { invites: state.invites } })
    }
    if (path === '/devices' && method === 'GET') return route.fulfill({ json: { devices: state.devices } })
    const [, coll, id] = path.match(/^\/(invites|devices)\/(.+)$/) || []
    if (coll === 'invites' && method === 'DELETE') {
      const inv = state.invites.find(i => i.id === id)
      if (inv) inv.status = 'canceled'
      return route.fulfill({ json: { ok: true } })
    }
    if (coll === 'devices' && method === 'DELETE') {
      const dev = state.devices.find(d => d.id === id)
      if (dev) dev.status = 'revoked'
      return route.fulfill({ json: { revoked: true } })
    }
    return route.fulfill({ status: 404, json: { error: { message: 'not found' } } })
  })
  return state
}

// Authentication on, the viewer an administrator.
export async function mockAdmin(page) {
  const user = { id: 'u1', name: 'Admin', role: 'admin', permissions: {} }
  await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], user } }))
  await page.route('**/api/auth/me', route => route.fulfill({ json: { user, permissions: {} } }))
  await page.route('**/api/auth/quota', route => route.fulfill({ json: { quotas: [] } }))
}

// A remote invite link as the other LocalAI would make it.
export function remoteInviteLink({ kind = 'remote', ttl = 480, pass = true, label = 'Branch LocalAI' } = {}) {
  const e = Math.floor(Date.now() / 1000) + ttl
  return `localai://pair?v=1&k=${kind}&p=${REMOTE_PEER}&c=R2DX7KQMAB&e=${e}&n=${encodeURIComponent(label)}&r=${encodeURIComponent(RELAY_ADDR)}${pass ? '&x=4MPT8XQC' : ''}`
}

// ---- The sharing center (Cluster -> Sharing) ------------------------------------

export const LENDER_PEER = '12D3KooWWw2sPqT4vX2mHcR8yLdQe5Gh6iKoPzLn3Mp'

export function shareRows() {
  return [
    { id: 'sh-1', kind: 'folder', ref: 'f1', name: 'Reports', owner: 'u1', audience: { mode: 'all' }, direction: 'out', access: 'read', state: 'active', created_at: ago(900_000), updated_at: ago(900_000) },
    { id: 'sh-2', kind: 'agent', ref: 'ag1', name: 'Writer', owner: 'u1', audience: { mode: 'peers', peers: [DEVICE_PEER] }, direction: 'out', access: 'invoke', state: 'active', params: JSON.stringify({ tools: ['addon:notes'] }), created_at: ago(800_000), updated_at: ago(800_000) },
    { id: 'sh-3', kind: 'worker', ref: 'this-machine', name: 'Workstation', owner: 'u1', audience: { mode: 'groups', groups: ['g1'] }, direction: 'out', access: 'lend', state: 'active', created_at: ago(700_000), updated_at: ago(700_000) },
    { id: 'sh-4', kind: 'collection', ref: 'Manuals', name: 'Manuals', owner: 'u1', audience: { mode: 'all' }, direction: 'out', access: 'read', state: 'paused', created_at: ago(600_000), updated_at: ago(600_000) },
  ]
}

export function catalogPeers() {
  return [
    {
      peer_id: DEVICE_PEER, name: "Alex's laptop", online: true,
      shares: [
        { id: 'r-1', kind: 'folder', name: 'Photos', access: 'read', title: 'Photos', ops: [{ name: 'read', access: 'read' }], ref: `${DEVICE_PEER}:r-1` },
        { id: 'r-2', kind: 'agent', name: 'Researcher', access: 'invoke', title: 'Researcher', summary: 'Reads papers', ops: [{ name: 'chat', access: 'invoke' }], meta: { tools: [{ id: 'mcp:web', name: 'web' }] }, ref: `${DEVICE_PEER}:r-2` },
      ],
    },
    {
      peer_id: LENDER_PEER, name: 'Lab GPU box', online: true,
      shares: [
        { id: 'r-3', kind: 'worker', name: 'Lab GPU', access: 'lend', title: 'Lab GPU', ops: [{ name: 'lend', access: 'lend' }], meta: { resources: { gpu: true, vram_gb: 24 } }, ref: `${LENDER_PEER}:r-3` },
      ],
    },
    { peer_id: REMOTE_PEER, name: 'Branch LocalAI', online: false, error: 'offline', shares: [] },
  ]
}

export function leaseRows() {
  return [{ id: 'ls-1', share: 'sh-3', borrower: DEVICE_PEER, resources: { gpu: true, vram_gb: 24, cpu_cores: 16, memory_gb: 64 }, caps: { max_vram_gb: 12 }, state: 'pending', since: ago(30_000) }]
}

// Answers the calls of the sharing center: the shares, the catalogs of the
// peers, the resources to pick from, the leases. Returns the state with the
// list of calls, so a spec can check what the page sent.
export async function mockSharing(page, { shares = shareRows(), peers = catalogPeers(), leases = leaseRows(), mounts = [], lent = [] } = {}) {
  const state = { shares: shares.map(s => structuredClone(s)), leases: leases.map(l => structuredClone(l)), calls: [] }
  await page.route('**/api/p2p/status', route => route.fulfill({ json: p2pStatus('share') }))
  await page.route(/\/api\/p2p\/(shares|shared-with-me|leases)(\/[^?]*)?(\?.*)?$/, async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace(/^.*\/api\/p2p/, '')
    const method = req.method()
    let body = null
    try { body = req.postDataJSON() } catch { body = null }
    state.calls.push({ method, path, body })
    if (path === '/shares' && method === 'GET') return route.fulfill({ json: { shares: state.shares } })
    if (path === '/shares' && method === 'POST') {
      const s = { id: `sh-${state.shares.length + 1}`, owner: 'u1', direction: 'out', state: 'active', created_at: ago(0), updated_at: ago(0), name: body.name || body.ref, access: { folder: 'read', collection: 'read', agent: 'invoke', worker: 'lend' }[body.kind], ...body }
      state.shares.push(s)
      return route.fulfill({ status: 201, json: s })
    }
    if (path === '/shares/resources') {
      const kind = new URL(req.url()).searchParams.get('kind')
      const options = {
        agent: [{ ref: 'ag1', name: 'Writer', tools: [{ id: 'addon:notes', name: 'notes', description: 'add-on' }, { id: 'mcp:web', name: 'web', description: 'MCP server' }] }],
        collection: [{ ref: 'Manuals', name: 'Manuals' }],
        worker: [{ ref: 'this-machine', name: 'This machine', resources: { gpu: true, vram_gb: 24, cpu_cores: 16 } }],
        folder: [],
      }[kind] || []
      return route.fulfill({ json: { kind, options, peers: [{ peer_id: DEVICE_PEER, name: "Alex's laptop" }, { peer_id: LENDER_PEER, name: 'Lab GPU box' }], groups: [{ id: 'g1', name: 'Family', members: 2 }], people: [{ id: 'u2', name: 'Sam' }] } })
    }
    const m = path.match(/^\/shares\/([^/]+)$/)
    if (m && method === 'PATCH') {
      const s = state.shares.find(x => x.id === m[1])
      Object.assign(s, body)
      return route.fulfill({ json: s })
    }
    if (m && method === 'DELETE') {
      state.shares = state.shares.filter(x => x.id !== m[1])
      return route.fulfill({ status: 204, body: '' })
    }
    if (path === '/shared-with-me') return route.fulfill({ json: { peers, mounts, lent } })
    if (path === '/leases') return route.fulfill({ json: state.leases })
    if (path.startsWith('/leases/') && method === 'POST') {
      state.leases = state.leases.filter(l => l.id !== path.split('/')[2])
      return route.fulfill({ status: 204, body: '' })
    }
    return route.fulfill({ status: 204, body: '' })
  })
  return state
}
