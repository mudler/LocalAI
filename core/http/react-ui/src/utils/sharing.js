// Pure helpers of the sharing center (Cluster -> Sharing): the kinds of share,
// the audience, the body of a create, and the way the catalogs of the peers
// are read. No React and no fetch, so the unit tests read them directly.

export const SHARE_KINDS = ['folder', 'collection', 'agent', 'worker']

// What a kind grants, and the one operation it opens.
export const KIND_ACCESS = { folder: 'read', collection: 'read', agent: 'invoke', worker: 'lend' }

export const KIND_ICON = { folder: 'folder', collection: 'database', agent: 'robot', worker: 'cpu' }

export const AUDIENCES = ['all', 'peers', 'groups', 'people']

// The audience that a new share starts with: every paired instance.
export function emptyForm(kind = 'folder') {
  return {
    kind, ref: '', name: '', access: KIND_ACCESS[kind],
    audience: { mode: 'all', peers: [], groups: [], people: [] },
    tools: [], caps: { max_vram_gb: '', max_parallel: '' }, autoApprove: false,
  }
}

// The list an audience mode chooses from.
export function audienceList(mode) {
  return { peers: 'peers', groups: 'groups', people: 'people' }[mode] || null
}

// Why a form cannot be sent yet: '' when it can.
export function formProblem(form) {
  if (!form.ref.trim() && form.kind !== 'worker') return 'ref'
  const key = audienceList(form.audience.mode)
  if (key && (form.audience[key] || []).length === 0) return 'audience'
  return ''
}

// The body of POST /api/p2p/shares.
export function createBody(form) {
  const audience = { mode: form.audience.mode }
  const key = audienceList(form.audience.mode)
  if (key) audience[key] = form.audience[key]
  const body = { kind: form.kind, ref: form.kind === 'worker' ? (form.ref || 'this-machine') : form.ref.trim(), audience }
  if (form.name.trim()) body.name = form.name.trim()
  if (form.kind === 'agent') body.params = { tools: form.tools }
  if (form.kind === 'worker') {
    const num = v => (String(v).trim() === '' ? 0 : Math.max(0, Math.floor(Number(v)) || 0))
    body.params = { caps: { max_vram_gb: num(form.caps.max_vram_gb), max_parallel: num(form.caps.max_parallel) }, auto_approve: !!form.autoApprove }
  }
  return body
}

// The patch of PATCH /api/p2p/shares/{id}: what the edit form may change.
export function patchBody(form, share) {
  const audience = { mode: form.audience.mode }
  const key = audienceList(form.audience.mode)
  if (key) audience[key] = form.audience[key]
  const patch = { name: form.name.trim() || share.name, audience }
  if (share.kind === 'agent') patch.params = { tools: form.tools }
  return patch
}

// The form of an existing share, for the edit dialog.
export function formOf(share) {
  const f = emptyForm(share.kind)
  let params = {}
  try { params = typeof share.params === 'string' ? JSON.parse(share.params) : (share.params || {}) } catch { params = {} }
  return {
    ...f, ref: share.ref, name: share.name, access: share.access,
    audience: { mode: share.audience?.mode || 'all', peers: share.audience?.peers || [], groups: share.audience?.groups || [], people: share.audience?.people || [] },
    tools: params.tools || [],
    caps: { max_vram_gb: params.caps?.max_vram_gb || '', max_parallel: params.caps?.max_parallel || '' },
    autoApprove: !!params.auto_approve,
  }
}

// How many entries an audience names, for the summary of a row.
export function audienceCount(a) {
  switch (a?.mode) {
    case 'peers': return (a.peers || []).length
    case 'groups': return (a.groups || []).length
    case 'people': return (a.people || []).length
    default: return 0
  }
}

// The tone of the state chip of a share.
export function stateTone(state) {
  return { active: 'ok', paused: 'idle', pending: 'warn', revoked: 'idle' }[state] || 'idle'
}

// One card per paired device, with what flows each way. `mine` are the shares
// of this instance; `peers` the catalogs of the peers. A share whose audience
// names peers counts for those peers; any other audience counts for every
// device, since the owner cannot see who of a group or of the people is on
// which device.
export function deviceCards(mine, peers) {
  return (peers || []).map(p => {
    const out = (mine || []).filter(s => s.state !== 'revoked' && (s.audience?.mode !== 'peers' || (s.audience.peers || []).includes(p.peer_id)))
    return { peer_id: p.peer_id, name: p.name, online: p.online, error: p.error, relayed: p.relayed, out: out.length, in: (p.shares || []).length }
  })
}

// The shares of the catalogs, flattened with their peer.
export function incomingRows(peers) {
  const rows = []
  for (const p of peers || []) {
    for (const s of p.shares || []) rows.push({ ...s, peer_id: p.peer_id, peer_name: p.name })
  }
  return rows
}

// The tools an agent share exposes, as the catalog meta lists them.
export function exposedTools(share) {
  return (share?.meta?.tools || []).map(t => t.name || t.id)
}

// The lines of a lease for the approval dialog: what was asked and the caps.
export function leaseSummary(lease) {
  const r = lease?.resources || {}
  const parts = []
  if (r.gpu || r.vram_gb) parts.push({ key: 'vram', value: r.vram_gb || 0 })
  if (r.cpu_cores) parts.push({ key: 'cpu', value: r.cpu_cores })
  if (r.memory_gb) parts.push({ key: 'memory', value: r.memory_gb })
  return parts
}
