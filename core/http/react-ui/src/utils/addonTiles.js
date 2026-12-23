// Pure rules of the Add-ons drawer and the Pinned section: how an app or a
// built-in entry becomes a tile, how tiles are searched and pinned. No React,
// no network.
import { localizedText } from '../components/addons/addonState.js'

// A person pins at most this many add-ons. The drawer has no cap.
export const PIN_CAP = 8
// The pins an administrator sets for everyone have a cap of their own.
export const ADMIN_PIN_CAP = 8

function detailPathFor(id) {
  return `/app/addons/${encodeURIComponent(id)}`
}

// A tile for an installed add-on. A tile never opens the main page of an
// add-on that is not running: the main page needs a live process.
export function tileFromApp(app, { language = 'en' } = {}) {
  const running = app.enabled === true && app.state === 'running'
  const state = running ? 'running' : 'stopped'
  const statusLine = app.enabled === true && (app.state === 'starting' || app.state === 'failed') ? app.state : ''
  const target = running && typeof app.mainPage === 'string' ? app.mainPage : ''
  return {
    id: app.id,
    source: 'app',
    title: localizedText(app, 'title', language) || app.id,
    // The English name, so a search finds the add-on by it in any language.
    englishTitle: app.title || app.id,
    englishDescription: app.description || '',
    titleKey: '',
    description: localizedText(app, 'description', language) || '',
    icon: app.icon || '',
    iconName: '',
    state,
    statusLine,
    target,
    detailPath: target ? '' : detailPathFor(app.id),
    app,
  }
}

// A tile for a built-in page add-on. Its page is a core route.
export function tileFromBuiltin(entry) {
  return {
    id: entry.id,
    source: 'builtin',
    title: entry.id,
    englishTitle: entry.id,
    englishDescription: '',
    titleKey: entry.titleKey || '',
    description: '',
    icon: '',
    iconName: entry.icon || 'puzzle',
    state: 'running',
    statusLine: '',
    target: entry.mainPath,
    detailPath: '',
    app: null,
  }
}

export function buildTiles(apps, builtin, { language = 'en' } = {}) {
  const first = (builtin || []).map(tileFromBuiltin)
  const taken = new Set(first.map(t => t.id))
  // The apps are in the alphabetical order of the language of the user, by the
  // title they read; the id breaks a tie so the order is stable.
  let collator
  try { collator = new Intl.Collator(language || undefined, { sensitivity: 'base', numeric: true }) } catch { collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true }) }
  const rest = [...(apps || [])]
    .filter(a => !taken.has(a.id))
    .map(a => tileFromApp(a, { language }))
    .sort((a, b) => collator.compare(a.title, b.title) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  return [...first, ...rest]
}

// titleOf draws the displayed title (a built-in title is a translation).
export function filterTiles(tiles, query, titleOf = (t) => t.title) {
  const q = String(query || '').trim().toLowerCase()
  if (!q) return tiles
  // The text in the user's language and the English text both count, so a
  // person finds an add-on by the name they know it by.
  const hit = (text) => String(text || '').toLowerCase().includes(q)
  return tiles.filter(t => hit(titleOf(t)) || hit(t.description) || hit(t.englishTitle) || hit(t.englishDescription) || hit(t.id))
}

// The pinned tiles, in the order the user chose. A pin without a tile (hidden,
// removed) is left out silently.
export function resolvePins(ids, tiles) {
  const byId = new Map(tiles.map(t => [t.id, t]))
  return (ids || []).map(id => byId.get(id)).filter(Boolean)
}

// Pin or unpin. At the cap, a new pin is refused and the caller asks the user
// to unpin one.
export function togglePin(ids, id, cap = PIN_CAP) {
  if (ids.includes(id)) return { ids: ids.filter(x => x !== id), needsUnpin: false }
  if (ids.length >= cap) return { ids, needsUnpin: true }
  return { ids: [...ids, id], needsUnpin: false }
}

export function movePin(ids, id, delta) {
  const i = ids.indexOf(id)
  const j = i + delta
  if (i < 0 || j < 0 || j >= ids.length) return ids
  const next = [...ids]
  ;[next[i], next[j]] = [next[j], next[i]]
  return next
}

// The pins of the sidebar come from three lists: the person's own pins, the
// pins an administrator set for everyone, and the ones of those the person
// dismissed. `lists` is {pinIds, globalIds, dismissedIds}.

// The effective pins in order: admin pins, then own pins, once each.
export function effectivePins({ pinIds = [], globalIds = [], dismissedIds = [] }) {
  const admin = globalIds.filter(id => !dismissedIds.includes(id))
  return [...new Set([...admin, ...pinIds])]
}

// What the Pin button of an add-on stands for: 'admin' (pinned for everyone),
// 'own', 'dismissed' (pinned for everyone and removed by this person) or 'none'.
export function pinState(id, { pinIds = [], globalIds = [], dismissedIds = [] }) {
  const forAll = globalIds.includes(id)
  if (forAll && !dismissedIds.includes(id)) return 'admin'
  if (pinIds.includes(id)) return 'own'
  return forAll ? 'dismissed' : 'none'
}

export const isPinned = (id, lists) => ['admin', 'own'].includes(pinState(id, lists))

// The writes of one press of the Pin button, as [list name, new ids] in the
// order to send them; null when the person is at the cap of their own pins.
export function pinSteps(id, lists, cap = PIN_CAP) {
  const { pinIds = [], dismissedIds = [] } = lists
  const own = pinIds.filter(x => x !== id)
  switch (pinState(id, lists)) {
    case 'own': return [['pinIds', own]]
    case 'dismissed': return [['dismissedIds', dismissedIds.filter(x => x !== id)]]
    case 'admin': return [
      ['dismissedIds', [...dismissedIds, id]],
      ...(pinIds.includes(id) ? [['pinIds', own]] : []),
    ]
    default: return pinIds.length >= cap ? null : [['pinIds', [...pinIds, id]]]
  }
}

// The own pins after moving id one place among the pins the person can order.
// A pin that is also set for everyone keeps the administrator's place.
export function moveOwnPin(lists, id, delta) {
  const { pinIds = [] } = lists
  const movable = pinIds.filter(x => pinState(x, lists) === 'own')
  const next = movePin(movable, id, delta)
  let i = 0
  return pinIds.map(x => (movable.includes(x) ? next[i++] : x))
}

// The sidebar entries of the pinned add-ons: the pinned tiles in pin
// order, each with the page it opens. A pin without a tile (not installed, hidden)
// is left out. A stopped add-on has no live main page, so it opens its page in Add-ons.
export function sidebarPinLinks(ids, tiles) {
  return resolvePins(ids, tiles).map(tile => ({
    id: tile.id,
    to: tile.target || tile.detailPath,
    title: tile.title,
    titleKey: tile.titleKey,
    icon: tile.icon,
    iconName: tile.iconName,
    source: tile.source,
    stopped: tile.state === 'stopped',
  }))
}

// previous when next says the same, so a poll that changed nothing keeps the
// identity of the list and nothing that depends on it runs again.
export const keepIfSame = (previous, next) => (JSON.stringify(previous) === JSON.stringify(next) ? previous : next)
