// The rules of the place picker: how places are grouped, searched, marked and
// named, and what a choice needs. No React and no network: the node unit tests
// drive it directly.

export const INBOX = 'inbox'
export const ANSWERS = ['me', 'verified', 'everyone']

const list = (v) => (Array.isArray(v) ? v : [])

export const bindingOf = (data, id) => list(data?.bindings).find((b) => b.id === id)
export const grantFor = (data, placeId) => list(data?.grants).find((g) => g.place === placeId)

// The name of the chat alone. The words for a chat that has no name come from
// the caller; two nameless places are told apart by the start of their ID.
export function chatName(place, words) {
  const name = String(place?.name || '')
  if (place?.type === 'inbox') return words.inbox
  if (place?.type === 'own') return words.own
  if (!name) {
    const short = String(place?.id || place?.place || '').slice(0, 4)
    return `${words.nameless[place?.type] || words.nameless.group} ${short}`.trim()
  }
  if (place?.type === 'channel' && !/^[#“]/.test(name)) return `#${name}`
  return name
}

// "#ops · Bot A": the one way a place is named. LocalAI notifications have no
// bot.
export function placeLabel(place, data, words) {
  const bot = bindingOf(data, place?.binding)
  const chat = chatName(place, words)
  return place?.type === 'inbox' || !bot?.name ? chat : `${chat} · ${bot.name}`
}

// The labels of the places an add-on has: all of them, or with receives only
// those that get (true) or do not get (false) the messages that name no place.
export const grantLabels = (data, words, receives) => list(data?.grants)
  .filter((g) => receives === undefined || (g.receives === true) === receives)
  .map((g) => placeLabel({ id: g.place, binding: g.binding, name: g.name, type: g.type || 'group' }, data, words))

// Where the add-on sends, in words: the places it sends to by itself, and then
// those that only its own settings name. join joins names in the language.
export function sendsTo(data, words, t, join) {
  const to = grantLabels(data, words, true)
  const only = grantLabels(data, words, false)
  return [to.length ? join(to) : '', only.length ? t('places.only', { places: join(only) }) : ''].filter(Boolean).join('. ')
}

// What a row warns about.
export function markers(place) {
  const out = []
  if (place.type === 'direct') out.push('direct')
  if (place.unknown) out.push('strangers')
  if (unverifiedReaders(place)) out.push('unverified')
  return out
}

export const unverifiedReaders = (place) => Boolean(place?.unverified) && (place.type === 'channel' || place.type === 'group')

// Who may answer is a question only where someone besides the person can read.
export const asksWhoAnswers = (place) => ['channel', 'group', 'direct'].includes(place?.type)

// "Only me" accepts nobody until the person is marked as "This is me", and a
// verification runs out. Returns '' when there is nothing to say.
export function verificationNeed(binding, answer) {
  const state = binding?.verification?.state
  if (!state) return ''
  if (answer === 'verified' && binding.verified === 0) return 'nobody'
  if (answer === 'me' && state === 'none') return 'none'
  if (state === 'expired') return answer === 'everyone' ? '' : 'expired'
  if (state === 'expiring') return answer === 'everyone' ? '' : 'expiring'
  return ''
}

export const visiblePlaces = (data, { inbox = true } = {}) => list(data?.places).filter((p) => inbox || p.type !== 'inbox')

// Whether the add-on has the place already. With `receiving`, the person adds
// it: one that only the add-on asked for does not get its messages yet, so it
// can still be added.
export const hasPlace = (data, placeId, receiving = false) => {
  const grant = grantFor(data, placeId)
  return Boolean(grant) && (!receiving || grant.receives === true)
}

// The places in the groups of the list, keeping the order of the server. query
// matches the label and the platform, without case. With `adding`, the places
// the add-on has form their own group, and only new ones are suggested.
export function groupPlaces(data, { query = '', inbox = true, words, adding = false, receiving = false, keep = [] } = {}) {
  const needle = String(query).trim().toLocaleLowerCase()
  const groups = { suggested: [], other: [], added: [], unavailable: [] }
  for (const place of pickerPlaces(data, keep, { inbox })) {
    if (needle) {
      const text = `${placeLabel(place, data, words)} ${bindingOf(data, place.binding)?.kind || ''}`.toLocaleLowerCase()
      if (!text.includes(needle)) continue
    }
    if (adding && hasPlace(data, place.id, receiving)) groups.added.push(place)
    else if (place.state !== 'ok') groups.unavailable.push(place)
    else if (place.suggested) groups.suggested.push(place)
    else groups.other.push(place)
  }
  return groups
}

// The listed places, and those of `keep` that the add-on has and that the list
// no longer shows (their connection was removed).
export function pickerPlaces(data, keep = [], { inbox = true } = {}) {
  const listed = visiblePlaces(data, { inbox })
  const extra = list(data?.grants)
    .filter((g) => keep.includes(g.place) && !listed.some((p) => p.id === g.place))
    .map((g) => ({ id: g.place, binding: g.binding, name: g.name, type: g.type || 'group', state: g.state || 'unavailable', reason: g.reason }))
  return [...listed, ...extra]
}

// The place IDs that an add-on's current choice names. current is one
// {connectionId, destinationId} or a list of them. A target that cannot be
// picked now is kept, so the add-on never loses it by opening the picker.
export function currentPlaces(data, current, { multiple = false, inbox = true } = {}) {
  const wanted = (Array.isArray(current) ? current : current ? [current] : []).map((c) => c?.destinationId).filter(Boolean)
  const ids = list(data?.grants).filter((g) => wanted.includes(g.destinationId) && (inbox || g.type !== 'inbox')).map((g) => g.place)
  return multiple ? ids : ids.slice(0, 1)
}

export function togglePlace(selected, id, multiple) {
  if (!multiple) return [id]
  return selected.includes(id) ? selected.filter((x) => x !== id) : [...selected, id]
}

// What the sentence above the confirm button names.
export function consentOf(data, selected, words) {
  const places = selected.map((id) => list(data?.places).find((p) => p.id === id)).filter(Boolean)
  return {
    posts: places.filter((p) => p.type !== 'inbox').map((p) => placeLabel(p, data, words)),
    inbox: places.some((p) => p.type === 'inbox'),
    unverified: places.filter(unverifiedReaders).map((p) => chatName(p, words)),
  }
}

// The reason codes that the words of the page cover; any other code of a
// platform is shown as it is.
const DELIVERY_WORDS = ['off', 'queue_full', 'removed', 'unavailable', 'failed']
export function deliveryProblem(result) {
  const reason = result?.reason || ''
  const word = DELIVERY_WORDS.includes(reason) ? reason : ''
  const detail = result?.error && result.error !== reason ? result.error : ''
  return { word, code: word ? '' : reason, detail }
}

// A channel is shown with its mark, wherever its name came from: the same rule
// as the server has. A quoted name, chosen by strangers, stays as it is.
export const channelName = (name) => !name || /^[#\u201c]/.test(name) ? name || '' : `#${name}`

// The channel grants saved before places existed, for one connection of the
// add-on. `approved` is what the connection offers now. A grant on any other
// channel is paused until the person confirms it again, which makes a place:
// then it is shown with the places and not here.
export function savedChannels(data, approved, binding, channels) {
  const labels = new Map(list(approved).map((c) => [c.id, c.label || c.id]))
  const granted = new Set(list(data?.grants).map((g) => g.place))
  return list(channels).flatMap((id) => {
    const ref = list(data?.channels).find((c) => c.binding === binding && c.channel === id)
    const paused = !labels.has(id)
    if (paused && ref && granted.has(ref.place)) return []
    const listed = ref && list(data?.places).find((p) => p.id === ref.place)
    return [{ id, label: labels.get(id) || listed?.name || id, paused, place: listed && listed.state === 'ok' ? ref.place : '' }]
  })
}

// The saved channels of every connection that are paused: what the page lists
// beside the places, to confirm or remove.
export function pausedChannels(data, bindings) {
  const byBinding = new Map()
  for (const c of list(data?.channels)) byBinding.set(c.binding, [...(byBinding.get(c.binding) || []), c.channel])
  return [...byBinding].flatMap(([binding, ids]) => {
    const bot = list(bindings).find((b) => b.id === binding)
    return savedChannels(data, bot?.channels, binding, ids).filter((c) => c.paused).map((c) => ({ ...c, binding }))
  })
}

// The rail says once where the add-on sends: the places and then what the
// default connections take.
export function sentToPlaces(lines, title, places) {
  if (!places) return lines
  const route = lines.find((l) => l.id === 'binding')
  return [{ id: 'places', icon: 'send', title, text: [places, route?.text].filter(Boolean).join('. ') }, ...lines.filter((l) => l !== route)]
}

// The options an add-on may pass to sdk.delegation.pickPlace, checked.
export function pickOptions(options = {}) {
  const o = options || {}
  const need = (ok, what) => { if (!ok) throw new TypeError(what) }
  const purposes = o.purposes === undefined ? [] : o.purposes
  need(Array.isArray(purposes) && purposes.length <= 8 && purposes.every((p) => typeof p === 'string' && /^[a-z][a-z0-9-]{0,31}$/.test(p)), 'purposes are IDs of the add-on\'s notify purposes')
  const resourceId = o.resourceId ?? ''
  need(typeof resourceId === 'string' && resourceId.length <= 256, 'resourceId is a string')
  const current = (Array.isArray(o.current) ? o.current : o.current ? [o.current] : []).slice(0, 32).map((c) => {
    need(typeof c?.destinationId === 'string' && c.destinationId.length <= 128, 'current names destinations: {connectionId, destinationId}')
    return { connectionId: String(c.connectionId || ''), destinationId: c.destinationId }
  })
  return { purposes: [...purposes], resourceId, current, multiple: o.multiple === true, inbox: o.inbox === true }
}

// The view with the chat name of each saved channel on its connection, so a
// channel that is no longer approved is not shown as a bare ID.
export function withChannelNames(view, data) {
  return {
    ...view,
    bindings: list(view?.bindings).map((b) => ({
      ...b,
      channelNames: Object.fromEntries(list(data?.channels).filter((c) => c.binding === b.id)
        .map((c) => [c.channel, list(data?.places).find((p) => p.id === c.place)?.name]).filter((x) => x[1])),
    })),
  }
}
