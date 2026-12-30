// The change proposals of the chats (tool card change_proposal): a model asks
// to change something that lasts, the person confirms. One rule set for every
// kind (memory, profile, and the ones that come later) and every source (a
// Studio chat, a connector chat of any platform). Pure rules, so a node test
// drives them.

export const CHANGE_PROPOSAL_CARD = 'change_proposal'

// Sent on window when a card answers a proposal, so the counts read again.
export const CHANGES_EVENT = 'localai:changes'

// The ids of the change proposals in a run of transcript lines, in order.
export function changeProposalIds(items) {
  return (items || [])
    .filter((m) => m.role === 'tool' && m.card?.kind === CHANGE_PROPOSAL_CARD && m.card.id)
    .map((m) => m.card.id)
}

// What the card of a proposal shows, from the server's record (or the error
// of that call): pending, applied, dismissed, expired, reverted or stale as the
// server keeps it, removed on a 404 and error otherwise. A pending proposal
// whose time ran out counts as expired at once: the server settles it on the
// next read, and the card must not offer a button that cannot work.
export function changeProposalView(p, err, now = Date.now()) {
  if (err) return err.status === 404 ? { kind: 'removed' } : { kind: 'error', message: err.message }
  const known = ['pending', 'applied', 'dismissed', 'expired', 'reverted', 'stale']
  if (!known.includes(p?.status)) return { kind: 'error', message: `unknown change state ${p?.status}` }
  let kind = p.status
  if (kind === 'pending' && p.expires && Date.parse(p.expires) <= now) kind = 'expired'
  return { kind, proposal: p, canUndo: kind === 'applied' && (!!p.rev || p?.kind === 'knowledge' || p?.kind === 'page_grant') }
}

// A knowledge change adds an entry to a collection instead of writing a file of
// the home, so it has no change set (rev stays 0) and its target is the name
// of the collection, not a path. Undo removes the entry.
export const writesElsewhere = (p) => p?.kind === 'knowledge' || isVoiceProfile(p) || isPluginAction(p) || isDelivery(p) || isPageGrant(p)

// A page_grant proposal publishes one model or saved agent of the person for
// one of their pages: the viewers of the page call it as the person, within
// limits. It writes no file and has nothing to edit; Undo revokes it.
export const isPageGrant = (p) => p?.kind === 'page_grant'

// What the card shows of a page_grant proposal, or null when it cannot be
// read: the page (the target), what is published and the limits of each viewer.
export function pageGrantFields(p) {
  try {
    const c = JSON.parse(p?.content || '{}')
    if ((c.kind !== 'model' && c.kind !== 'agent') || typeof c.id !== 'string' || c.id === '') return null
    const n = (v) => (Number.isInteger(v) && v > 0 ? v : 0)
    return { page: String(p.target || ''), kind: c.kind, id: c.id, rate: n(c.limits?.rate_per_minute), tokens: n(c.limits?.daily_tokens) }
  } catch {
    return null
  }
}

// A voice profile proposal saves a recording as a voice-cloning profile. The
// person confirms that the speaker agreed; there is nothing to edit, and Undo is
// the delete button of the Voice library.
export const isVoiceProfile = (p) => p?.kind === 'voice_profile'

// The sentence under a proposal that did not apply. A delivery change writes no
// file, so an outdated one has words of its own.
export const changeWhyKey = (kind, p) => `changes.why.${kind === 'stale' && isDelivery(p) ? 'staleDelivery' : kind}`

// What Ask again sends to the assistant.
export const askAgainKey = (p) => isDelivery(p) ? 'changes.askAgainDeliveryText' : 'changes.askAgainText'

// A delivery proposal adds or removes a place where an add-on may reach the
// person. Only their confirmation, from their own tab, writes it.
export const isDelivery = (p) => p?.kind === 'delivery'

// What the card shows of a delivery proposal, or null when it cannot be read.
export function deliveryFields(p) {
  try {
    const c = JSON.parse(p?.content || '{}')
    if ((c.op !== 'add' && c.op !== 'remove') || !c.addon || !c.item) return null
    return {
      op: c.op, addon: String(c.addon), addonName: String(c.addonName || c.addon), item: c.item,
      answer: c.item.type === 'inbox' || c.op !== 'add' ? '' : String(c.answer || 'me'),
      oldAnswer: c.op === 'add' ? String(c.oldAnswer || '') : '',
      before: Array.isArray(c.before) ? c.before : [], after: Array.isArray(c.after) ? c.after : [],
      defaults: Array.isArray(c.defaults) ? c.defaults.map(String) : [],
    }
  } catch {
    return null
  }
}

// A place of a delivery proposal in words; t is the chats translator.
export function deliveryPlace(item, t) {
  if (item?.type === 'inbox') return t('changes.delivery.type.inbox')
  let name = item?.name || ''
  if (item?.type === 'own') name = t('changes.delivery.type.own')
  else if (!name) name = t(item?.type === 'direct' ? 'changes.delivery.type.direct' : 'changes.delivery.type.chat')
  if (item?.bot) name = `${name} · ${item.bot}`
  // Set only when who may answer there is what changes.
  return item?.answer ? `${name} (${t(`changes.delivery.who.${item.answer}`)})` : name
}

// A plugin proposal is an action of the plugins tool of an assistant chat
// (install, switch, remove, new marketplace) that runs when the person
// confirms. There is nothing to edit, and Undo is on the Plugins tab.
export const isPluginAction = (p) => p?.kind === 'plugin'

// What the card shows of a plugin proposal: the fields of the action, kept as
// the JSON content of the proposal. Only the fields the action uses are set.
export function pluginActionFields(p) {
  try {
    const c = JSON.parse(p?.content || '{}')
    const rows = [['action', c.action], ['plugin', c.plugin], ['scope', c.scope], ['install', c.id], ['source', c.source], ['ref', c.ref], ['marketplace', c.marketplace]]
    return rows.filter(([, v]) => typeof v === 'string' && v !== '').map(([k, v]) => [k, v])
  } catch {
    return []
  }
}

// What the card shows of a voice profile proposal: the arguments of the create
// call, kept as the JSON content of the proposal.
export function voiceProfileFields(p) {
  try {
    const c = JSON.parse(p?.content || '{}')
    // Further clips of the same voice are listed with the first, so the person
    // sees every file that would be cloned.
    const extra = Array.isArray(c.extra_clips) ? c.extra_clips : []
    const audio = [String(c.audio || ''), ...extra.map((e) => String(e?.audio || ''))].filter(Boolean).join(', ')
    const transcript = extra.length === 0
      ? String(c.transcript || '')
      : [c.transcript, ...extra.map((e) => e?.transcript)].map((t, i) => `${i + 1}. ${String(t || '')}`).join(' ')
    return {
      name: String(c.name || ''), audio, transcript, language: String(c.language || ''),
      clip: voiceClipText(c, extra.length + 1),
    }
  } catch {
    return { name: '', audio: '', transcript: '', language: '', clip: '' }
  }
}

// The pin of the recording, as the server took it when the model asked: the
// size, the duration and the first 8 hex characters of the SHA-256. The server
// refuses the confirmation when the file no longer matches. An empty string for
// a proposal that has no pin.
// For several clips the size and the duration are the totals, and the hash
// covers them all in order.
export function voiceClipText(c, clips = 1) {
  const sha = String(c?.audio_sha256 || '')
  if (!sha) return ''
  const parts = clips > 1 ? [`${clips} clips`, byteText(Number(c.audio_bytes))] : [byteText(Number(c.audio_bytes))]
  const ms = Number(c.audio_ms)
  if (Number.isFinite(ms) && ms > 0) parts.push(`${(ms / 1000).toFixed(1)} s`)
  parts.push(`SHA-256 ${sha.slice(0, 8)}`)
  return parts.filter(Boolean).join(' · ')
}

// The most a knowledge text may hold, as the server bounds it
// (contract.MaxKnowledgeBytes).
export const KNOWLEDGE_MAX_BYTES = 64 * 1024

// What the server stores for a knowledge change: the summary as a title, then
// the text (see knowledgeEntryText in core/services/studio/knowledge.go).
export const knowledgeEntryText = (p) => `# ${p?.summary || ''}\n\n${String(p?.content || '').trim()}\n`

// How many passages a text becomes when it is added to a collection, and so how
// many are embedded. The engine cuts a text at word boundaries into passages of
// at most `size` characters that share `overlap` characters, so this is an
// estimate: a text that fits in one passage is exactly one, a longer one is
// about length / (size - overlap). The defaults are the ones of the server.
export function estimatePassages(text, size = 400, overlap = 0) {
  const bytes = new TextEncoder().encode(String(text || '')).length
  const max = Number.isFinite(size) && size > 0 ? size : 400
  if (bytes <= max) return 1
  const ov = Number.isFinite(overlap) && overlap > 0 ? Math.min(overlap, max - 1) : 0
  return Math.ceil((bytes - ov) / (max - ov))
}

// The first lines of a text, for the preview of a knowledge change.
export function previewLines(text, max = 20) {
  const lines = String(text || '').replace(/\s+$/, '').split('\n')
  return { shown: lines.slice(0, max), more: Math.max(0, lines.length - max) }
}

// The key of the words that open the receipt of an applied change. A note that
// the host saved at once because the person chose so says "Saved to memory"; a
// change the person confirmed says "Applied". Both keep the Undo.
export function appliedReceiptKey(p) {
  return p?.auto ? 'changes.receipt.savedAuto' : 'changes.receipt.applied'
}

// Where a proposal came from, without naming a platform. kind '' is a chat
// the person watches; any other kind is the host's name for the origin (a
// connector), id names the binding and sender, when the host knows it, the
// person who wrote.
export function sourceOfProposal(p) {
  const s = p?.source || {}
  if (!s.kind) return { kind: 'chat', id: '', sender: '' }
  return { kind: s.kind, id: s.id || '', sender: s.sender || s.sender_name || '' }
}

// Whether the target and the scope are worth a line: a profile or an agent
// change names the agent.
export function scopeOfProposal(p) {
  return { scope: p?.scope || 'user', agent: p?.agent || '' }
}

// The path the proposal would write, inside the home, for the Files API.
export function targetPath(p) {
  const t = String(p?.target || '')
  return t.startsWith('/') ? t : `/${t}`
}

// The time left before a pending proposal expires: { hours, minutes } rounded
// up to the minute, or null once it is over.
export function timeLeft(p, now = Date.now()) {
  const ms = Date.parse(p?.expires || '') - now
  if (!Number.isFinite(ms) || ms <= 0) return null
  const total = Math.ceil(ms / 60000)
  return { hours: Math.floor(total / 60), minutes: total % 60 }
}

// A kind the card has no wording for is shown by its raw name.
export const KNOWN_KINDS = ['memory', 'profile', 'skill', 'page', 'page_grant', 'dashboard', 'knowledge', 'voice_profile', 'plugin', 'delivery']
export const KNOWN_SCOPES = ['user', 'agent', 'channel', 'project']

// A short, readable size.
export function byteText(n) {
  if (!Number.isFinite(n)) return ''
  if (n < 1024) return `${n} B`
  return `${(n / 1024).toFixed(n < 10240 ? 1 : 0)} KiB`
}

// The display name of the person who proposed a change for the owner's project,
// or '' for a proposal the owner's own chat made. The server sets it only for
// a proposal from another person, and never as an account.
export const proposalProposer = (p) => (typeof p?.proposer === 'string' ? p.proposer : '')

// The project a proposal is for: its label when the record has one, else the
// slug in the target ("Projects/<slug>/..."), as words. '' for a target that
// is not in a project.
export function proposalProject(p) {
  if (typeof p?.project === 'string' && p.project) return p.project
  const m = /^\/?Projects\/([^/]+)\//.exec(String(p?.target || ''))
  if (!m) return ''
  const words = m[1].replace(/[-_]+/g, ' ').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}

// A proposal from another person that the server voided: it settled as stale
// because that person can no longer edit the project.
export const proposalVoidedForProposer = (p) => p?.status === 'stale' && proposalProposer(p) !== ''

// The pending proposals that write the memory of one project: the target is
// "Projects/<slug>/memory/<file>" (a leading slash is allowed).
export function proposalsForProject(list, slug) {
  if (!slug || !Array.isArray(list)) return []
  const prefix = `Projects/${slug}/memory/`
  return list.filter(p => p?.status === 'pending' && String(p.target || '').replace(/^\//, '').startsWith(prefix))
}
