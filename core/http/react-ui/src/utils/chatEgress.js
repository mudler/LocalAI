// The network of a chat's isolated commands, as the chat page shows it. Pure
// functions over GET /api/chats/{id}/egress, so the node unit tests cover them.

export const PRESETS = ['off', 'registries', 'all']

const rank = (p) => Math.max(0, PRESETS.indexOf(p))

// Whether a preset is above the administrator's limit.
export function aboveCeiling(preset, ceiling) { return rank(preset) > rank(ceiling) }

// What applies to the chat: the lower of its own choice and the limit. The
// server sends it as `effective`; the fallback keeps a stale view honest.
export function appliedPreset(egress) {
  const ceiling = egress?.ceiling || 'off'
  const preset = egress?.preset || 'off'
  return egress?.effective || (aboveCeiling(preset, ceiling) ? ceiling : preset)
}

// The chat's own choice when it is wider than the limit (so it does not
// apply), else ''. The row says it in words and never highlights it.
export function askedAboveLimit(egress) {
  const preset = egress?.preset || 'off'
  return aboveCeiling(preset, egress?.ceiling || 'off') ? preset : ''
}

// The title the add-on that runs the commands declares for a preset, or ''
// when it declares none (the page then uses its own text).
export function declaredPresetTitle(egress, id) {
  const list = egress?.network?.presets
  return (Array.isArray(list) && list.find(p => p.id === id)?.title) || ''
}

// The three choices of the Network row: each with whether it is what applies,
// whether the limit blocks it and the title the add-on declares for it ('' for
// the page's own text).
export function presetChoices(egress) {
  const ceiling = egress?.ceiling || 'off'
  const chosen = appliedPreset(egress)
  return PRESETS.map(p => ({ id: p, chosen: p === chosen, limited: aboveCeiling(p, ceiling), title: declaredPresetTitle(egress, p) }))
}

// The text of a preset: the add-on's title for it, else the page's own.
export function presetLabel(egress, id, t) {
  return declaredPresetTitle(egress, id) || t(`egress.preset.${id}`)
}

// What the Tools menu shows: the row, a line saying the settings do not
// apply to commands on this machine, or nothing. The row needs the add-on
// that runs the commands to draw the network-policy host control (addon).
export function networkMode(egress) {
  if (!egress || !egress.loaded) return 'hidden'
  // A new chat shows the row or nothing: the lines about commands that run on
  // this machine or an unverified provider are for a chat that has started.
  if (egress.draft && !(egress.applies && egress.addon)) return 'hidden'
  if (egress.applies) return egress.addon ? 'row' : 'hidden'
  return egress.applies_reason === 'host' ? 'host' : 'unverified'
}

// A chat that does not exist yet has no sandbox bound to it, so the server
// cannot say that the network policy is enforced (applies stays false). The row
// is still offered when the add-on that would run the commands draws the
// network controls (addon) and the sandbox profiles say an isolating add-on
// runs them (profilesApply): the choice is saved with the chat, and the
// administrator's limit applies to it then. choice is the preset picked in the
// draft, '' for none; a choice above the limit is ignored.
export function draftEgressView(res, profilesApply, choice = '') {
  const view = { ...(res || {}), draft: true }
  if (!view.applies && view.addon && profilesApply && view.applies_reason !== 'host') {
    view.applies = true
    view.applies_reason = ''
  }
  const ceiling = view.ceiling || 'off'
  if (PRESETS.includes(choice) && !aboveCeiling(choice, ceiling)) {
    view.preset = choice
    view.effective = choice
  }
  return view
}

// The preset to save once the chat exists: the draft's choice, when it differs
// from what a new chat starts with and the limit admits it; else ''.
export function draftPresetToSave(res, choice) {
  if (!PRESETS.includes(choice)) return ''
  if (choice === (res?.preset || 'off')) return ''
  return aboveCeiling(choice, res?.ceiling || 'off') ? '' : choice
}

// The domains the Custom choice reaches beyond the built-in package
// registries, as the administrator wrote them: the extra registries, then the
// always-allowed hosts (patterns such as *.example.com or * stay as written).
// Both are existing settings; the server sends them with the chat's network.
export function customDomains(egress) {
  const extra = (egress?.registries || []).filter(r => r?.id === 'extra').flatMap(r => r.hosts || [])
  const seen = new Set()
  return [...extra, ...(egress?.allowed_hosts || []), ...(egress?.allowed_destinations || [])].filter(h => h && !seen.has(h) && seen.add(h))
}

export function canBlockDestination(egress, host) {
  return !egress.draft && !!egress.addon && !!egress.allowed_destinations?.includes(host) &&
    !egress.rules.some(r => r.destination_deny && r.provider === egress.addon && hostPort(r) === host)
}

// A consent rule and a destination block can share a host and port.
export const ruleKey = r => `${hostPort(r)}:${r.destination_deny ? `destination:${r.provider || ''}` : 'ordinary'}`

export const hostPort = (c) => `${c.host}:${c.port}`

// The cards of a chat, newest first, with the pending ones before the others.
export function sortedCards(cards) {
  return [...(cards || [])].sort((a, b) => {
    const pa = a.state === 'pending' ? 0 : 1
    const pb = b.state === 'pending' ? 0 : 1
    if (pa !== pb) return pa - pb
    return String(b.asked_at || '').localeCompare(String(a.asked_at || ''))
  })
}

// The card to draw under a tool line: the pending card a live call waits on,
// or an answered card of that call. byTool maps a tool_seq to its cards.
export function cardsByTool(cards) {
  const out = new Map()
  for (const c of cards || []) {
    const k = c.tool_seq || 0
    if (!out.has(k)) out.set(k, [])
    out.get(k).push(c)
  }
  return out
}

// The i18n key of a card's one-line summary once it is answered.
export function cardStateKey(card) {
  switch (card?.state) {
    case 'once': return 'allowedOnce'
    case 'chat': return 'allowedChat'
    case 'denied': return 'denied'
    case 'expired': return 'expired'
    case 'refused': return 'refused'
  }
  return 'pending'
}

// The answers a person may give a card: a private target needs an
// administrator to allow it; anyone who owns the chat may deny. A card that
// expired with its turn may still be answered: the answer is kept for the
// next command (Allow once for ten minutes, the others as a rule).
export function cardAnswers(card, isAdmin) {
  if (!card || (card.state !== 'pending' && card.state !== 'expired')) return []
  // The limit does not admit the host: no answer can make it work.
  if (card.above_ceiling) return []
  if (card.private && !isAdmin) return ['deny']
  return ['once', 'chat', 'deny']
}

// What the limit set by the administrator means for the chat: 'off' when it
// allows no network at all, 'capped' when it allows less than all public
// sites, '' when it does not limit anything.
export function ceilingKind(egress) {
  const c = egress?.ceiling || 'off'
  if (c === 'off') return 'off'
  return c === 'all' ? '' : 'capped'
}
