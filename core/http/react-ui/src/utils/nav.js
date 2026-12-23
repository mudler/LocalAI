// Pure rules of nav.json, the order of the sidebar: reading the file, turning
// it into the sections the sidebar draws, the rows the Navigation editor
// edits, and the merge of an edit with a newer file. No React and no network,
// so the node unit tests load it.
//
// An item of the file is exactly one of:
//   {id}                  a built-in entry (home, files, ...), with label and hidden
//   {group}               a section title; the items after it belong to it
//   {type, page|chat|url} a link of the user's own
//   {addon}               where a pinned add-on goes, with label and hidden. It
//                         never pins one: without a pin it draws nothing.
// New chat, Chats, the settings entries and the search are not items: the file
// has no way to move or hide them.

import { SIDEBAR_BOTTOM_IDS, navBuiltins, sidebarGroups } from './navigationModel.js'
import { pageLinkTarget } from './pageLinks.js'

// The built-in ids in the order of the sidebar without a nav.json, as the
// server lists them (NavBuiltinIDs in Go).
export const NAV_BUILTIN_IDS = Object.freeze(['home', ...sidebarGroups.flatMap(g => g.ids), ...SIDEBAR_BOTTOM_IDS])
// The order in which a file's missing built-in entries are added after its
// last item. It stays as it was, so a written nav.json keeps its sidebar.
const APPEND_ORDER = Object.freeze(navBuiltins.map(b => b.id))
const GROUP_TITLES = Object.freeze({ workspace: 'Workspace', build: 'Build' })
// Home is where a chat starts; it can be moved and renamed but not hidden.
export const NAV_ALWAYS_SHOWN = Object.freeze(['home'])
// items does not count the rows of pinned add-ons, which have a bound of their
// own, so pinning never makes a full list unsavable.
export const NAV_LIMITS = Object.freeze({ items: 60, groups: 12, links: 30, addons: 32, label: 40 })
export const LINK_TYPES = Object.freeze(['page', 'chat', 'url'])

const PAGE_NAME = /^[a-z0-9][a-z0-9-]{0,63}$/
const ADDON_ID = /^[a-z][a-z0-9-]{0,63}$/
const CHAT_ID = /^[A-Za-z0-9_.-]{1,80}$/
const ICON = /^[a-z0-9-]{1,40}$/

const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v)
const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

// navUrlOk says whether u may be the address of a link: http or https, a host,
// no user name or password. The server checks the same rule (NavURLOK in Go).
export function navUrlOk(u) {
  if (typeof u !== 'string' || /[\s\\]/.test(u)) return false
  return !pageLinkTarget(u).error
}

// itemKind says what an item is: 'builtin', 'group', 'link', 'addon', or '' for
// a value that is none of them.
export function itemKind(it) {
  if (!isObject(it)) return ''
  const has = ['id', 'group', 'type', 'addon'].filter(k => it[k] !== undefined)
  if (has.length !== 1) return ''
  if (has[0] === 'id') return typeof it.id === 'string' && it.id ? 'builtin' : ''
  if (has[0] === 'group') return typeof it.group === 'string' && it.group.trim() ? 'group' : ''
  if (has[0] === 'addon') return typeof it.addon === 'string' && ADDON_ID.test(it.addon) ? 'addon' : ''
  if (!LINK_TYPES.includes(it.type)) return ''
  const target = it[it.type]
  if (typeof target !== 'string') return ''
  if (it.type === 'page') return PAGE_NAME.test(target) ? 'link' : ''
  if (it.type === 'chat') return CHAT_ID.test(target) ? 'link' : ''
  return navUrlOk(target) ? 'link' : ''
}

// rowKind is itemKind for a row of the editor, where a group whose title was
// just cleared is still a group (it is dropped when the rows are saved).
export const rowKind = (r) => (isObject(r) && typeof r.group === 'string' && r.id === undefined && r.type === undefined && r.addon === undefined ? 'group' : itemKind(r))

// itemKey names an item the way the merge matches them: a built-in by its id,
// a group by its title, a link by what it opens, a pinned add-on by its id.
export function itemKey(it) {
  switch (itemKind(it)) {
    case 'builtin': return `id:${it.id}`
    case 'group': return `group:${it.group}`
    case 'addon': return `addon:${it.addon}`
    case 'link': return `link:${it.type}:${it[it.type]}`
    default: return ''
  }
}

// isKnown says whether this version of LocalAI acts on the item. A built-in id
// the server does not list is kept in the file and ignored.
export const isKnown = (it) => itemKind(it) !== 'builtin' || NAV_BUILTIN_IDS.includes(it.id)

// readItems keeps the valid items of a file's list in order, once each, so a
// half-valid file (written by the assistant, or by a newer version) still
// shows what it can. Keys the editor does not know stay on the item.
export function readItems(data) {
  const list = Array.isArray(data?.items) ? data.items : []
  const seen = new Set()
  const out = []
  let addons = 0
  for (const raw of list) {
    const key = itemKey(raw)
    if (!key || seen.has(key)) continue
    seen.add(key)
    const it = { ...raw }
    if (typeof it.label !== 'string' || !it.label.trim() || it.label.length > NAV_LIMITS.label) delete it.label
    else it.label = it.label.trim()
    if (typeof it.icon !== 'string' || !ICON.test(it.icon)) delete it.icon
    if (typeof it.hidden !== 'boolean') delete it.hidden
    const addon = itemKind(it) === 'addon'
    if (addon ? addons >= NAV_LIMITS.addons : out.length - addons >= NAV_LIMITS.items) continue
    if (addon) addons++
    out.push(it)
  }
  return out
}

// The ui.json strings key of a built-in entry that a user may rename there.
// New chat, Recent chats and All chats have keys too, but nav.json cannot
// list them, so only Home is shared by both files.
const STRING_KEY_OF = Object.freeze({ home: 'nav.home' })

// entryLabel picks the label of a built-in sidebar entry when two files can
// rename it: the more specific one wins. A nav.json label names this entry in
// this place, so it beats the ui.json strings text, which beats the built-in
// label (the '' this returns). text(key) answers the strings text or ''.
export function entryLabel(id, navLabel, text = () => '') {
  if (typeof navLabel === 'string' && navLabel.trim()) return navLabel
  const key = STRING_KEY_OF[id]
  return (key && text(key)) || ''
}

// placePins gives every pin in pins (ids, in order) a row: the ones the list
// does not have follow the place of the Add-ons entry, whether or not that
// entry is shown.
export function placePins(list, pins = []) {
  const listed = new Set(list.filter(i => itemKind(i) === 'addon').map(i => i.addon))
  const missing = pins.filter(id => !listed.has(id)).map(addon => ({ addon }))
  const at = list.findIndex(i => i.id === 'addons')
  if (missing.length === 0 || at < 0) return list
  return [...list.slice(0, at + 1), ...missing, ...list.slice(at + 1)]
}

// sections turns the items of the file into what the sidebar draws:
// [{key, group, entries}], where group is the title (null before the first
// group) and an entry is {key, kind: 'builtin', id, label} or
// {key, kind: 'link', item} or {key, kind: 'addon', id, label}. A built-in entry the file does not list goes
// after the last item, in the default order, so a short list never loses one.
//
//   available   the built-in ids this viewer may see (features, role)
//   linkStatus  (item) => 'ok' | 'missing' | 'unknown' for a page or chat link
//   pins        the ids of the pinned add-ons to draw, in order
//
// Hidden entries (except Home), entries the viewer cannot use, links to
// something that is gone or not known yet, and groups left empty are skipped.
export function sections(items, { available, linkStatus = () => 'ok', pins = [] }) {
  let ordered = items.filter(isKnown)
  const listed = new Set(ordered.filter(i => itemKind(i) === 'builtin').map(i => i.id))
  for (const id of items.length ? APPEND_ORDER : NAV_BUILTIN_IDS) if (!listed.has(id)) ordered.push({ id })
  ordered = placePins(ordered, pins)
  const pinned = new Set(pins)

  const out = []
  let cur = { key: 'top', group: null, entries: [] }
  for (const it of ordered) {
    const kind = itemKind(it)
    if (kind === 'group') {
      out.push(cur)
      cur = { key: itemKey(it), group: it.group, entries: [] }
    } else if (kind === 'builtin') {
      if (!available.has(it.id)) continue
      if (it.hidden && !NAV_ALWAYS_SHOWN.includes(it.id)) continue
      cur.entries.push({ key: itemKey(it), kind: 'builtin', id: it.id, label: it.label })
    } else if (kind === 'link') {
      if (it.type !== 'url' && linkStatus(it) !== 'ok') continue
      cur.entries.push({ key: itemKey(it), kind: 'link', item: it })
    } else if (kind === 'addon') {
      if (!pinned.has(it.addon) || it.hidden) continue
      cur.entries.push({ key: itemKey(it), kind: 'addon', id: it.addon, label: it.label })
    }
  }
  out.push(cur)
  return out.filter(s => s.entries.length > 0)
}

// ---- The editor ----

// editorRows are the rows of the Navigation editor. With no list they are the
// default sidebar with its groups. Else every known item of the file in order,
// then the built-in entries it does not list, so each one can
// be moved and hidden. Every pinned add-on has a row where the sidebar draws
// it. extras are the items this version does not know; they
// are kept, after the rows, when the rows are saved.
export function editorRows(items, titles = GROUP_TITLES, pins = []) {
  if (items.length === 0) return { rows: placePins(defaultRows(titles), pins), extras: [] }
  const rows = items.filter(isKnown)
  const extras = items.filter(i => !isKnown(i))
  const listed = new Set(rows.filter(i => itemKind(i) === 'builtin').map(i => i.id))
  for (const id of APPEND_ORDER) if (!listed.has(id)) rows.push({ id })
  return { rows: placePins(rows, pins), extras }
}

// defaultRows is the sidebar without a nav.json: Home, then each group with
// its title and entries, then Models. titles names the groups.
export const defaultRows = (titles = GROUP_TITLES) => [
  { id: 'home' },
  ...sidebarGroups.flatMap(g => [{ group: titles[g.id] }, ...g.ids.map(id => ({ id }))]),
  ...SIDEBAR_BOTTOM_IDS.map(id => ({ id })),
]

// cleanRows shapes the rows for the file: keys that hold nothing are left out.
// Rows that are the default order with nothing changed save as an empty list,
// which is the sidebar's default and keeps new built-in entries in place.
export function cleanRows(rows, extras = [], collapse = true, titles = GROUP_TITLES, pins = []) {
  const out = []
  const seen = new Set()
  for (const raw of [...rows, ...extras]) {
    const { _uid, ...clean } = raw // _uid is the editor's own row id
    const it = typeof clean.group === 'string' ? { ...clean, group: clean.group.trim() } : { ...clean }
    const key = itemKey(it)
    if (!key || seen.has(key)) continue
    seen.add(key)
    if (typeof it.label === 'string') it.label = it.label.trim()
    if (!it.label) delete it.label
    if (!it.hidden || NAV_ALWAYS_SHOWN.includes(it.id)) delete it.hidden
    if (!it.icon) delete it.icon
    out.push(it)
  }
  return collapse ? collapseDefault(out, extras, titles, pins) : out
}

// collapseDefault turns the default order, untouched, into an empty list. The
// rows of the pins at their default place are part of that order.
export function collapseDefault(list, extras = [], titles = GROUP_TITLES, pins = []) {
  const plain = defaultRows(titles)
  return extras.length === 0 && (same(list, plain) || same(list, placePins(plain, pins))) ? [] : list
}

// pruneAddonRows is what a save keeps of the add-on rows. pinned lists the
// pinned add-ons: a row of another one stays only if it holds a name or is
// hidden. pinned is null when the pins were not read, and then nothing is
// dropped as unpinned. Past the bound, rows of unpinned add-ons go first.
export function pruneAddonRows(list, pinned) {
  if (!pinned) return list
  const set = new Set(pinned)
  let room = NAV_LIMITS.addons - list.filter(i => itemKind(i) === 'addon' && set.has(i.addon)).length
  return list.filter(i => {
    if (itemKind(i) !== 'addon' || set.has(i.addon)) return true
    if (!i.label && !i.hidden) return false
    return room-- > 0
  })
}

// fileItems are the items a save writes for the rows of the editor.
export function fileItems(rows, extras, titles = GROUP_TITLES, pins = [], pinned = null) {
  return collapseDefault(pruneAddonRows(cleanRows(rows, extras, false), pinned), extras, titles, pins)
}

// nextListed is the index of the next row up (delta -1) or down (1) from row i
// that the editor lists, or -1 at the end.
export function nextListed(rows, i, delta, listed) {
  for (let j = i + delta; j >= 0 && j < rows.length; j += delta) if (listed(rows[j])) return j
  return -1
}

// drawnPins are the ids of the pinned add-ons that the sections draw.
export const drawnPins = (secs) => secs.flatMap(s => s.entries.filter(e => e.kind === 'addon').map(e => e.id))

// counts says how many groups and links a list has, for the limits.
export function counts(rows) {
  let groups = 0
  let links = 0
  for (const r of rows) {
    const k = itemKind(r)
    if (k === 'group') groups++
    else if (k === 'link') links++
  }
  return { groups, links, items: rows.filter(r => itemKind(r) !== 'addon').length }
}

// canAdd says whether one more item of kind fits.
export function canAdd(rows, kind) {
  const c = counts(rows)
  if (c.items >= NAV_LIMITS.items) return false
  if (kind === 'group') return c.groups < NAV_LIMITS.groups
  if (kind === 'link') return c.links < NAV_LIMITS.links
  return true
}

// withGroup adds a group at the end; title is made unique in the list.
export function withGroup(rows, title) {
  const taken = new Set(rows.filter(r => itemKind(r) === 'group').map(r => r.group))
  let name = title
  for (let n = 2; taken.has(name); n++) name = `${title} ${n}`
  return [...rows, { group: name }]
}

// withLink adds a link at the end unless the list already has it.
export function withLink(rows, link) {
  if (rows.some(r => itemKey(r) === itemKey(link))) return rows
  return [...rows, link]
}

// rename sets or clears the label of a built-in entry or a link, or the title
// of a group. A group title must stay unique: a clash gets a number.
export function rename(rows, index, value) {
  const text = String(value ?? '').slice(0, NAV_LIMITS.label)
  return rows.map((r, i) => {
    if (i !== index) return r
    if (rowKind(r) === 'group') {
      const taken = new Set(rows.filter((x, j) => j !== index && rowKind(x) === 'group').map(x => x.group))
      let name = text
      for (let n = 2; text.trim() && taken.has(name); n++) name = `${text} ${n}`
      return { ...r, group: name }
    }
    const next = { ...r }
    if (text.trim()) next.label = text
    else delete next.label
    return next
  })
}

// setHidden hides or shows a built-in entry or a pinned add-on. Home is never
// hidden.
export function setHidden(rows, index, hidden) {
  return rows.map((r, i) => {
    if (i !== index || !['builtin', 'addon'].includes(itemKind(r)) || NAV_ALWAYS_SHOWN.includes(r.id)) return r
    const next = { ...r }
    if (hidden) next.hidden = true
    else delete next.hidden
    return next
  })
}

// ---- The merge ----

// mergeItem keeps, field by field, what the person changed (mine against
// base) on top of the newer item (theirs).
function mergeItem(base, mine, theirs) {
  const out = { ...theirs }
  for (const f of new Set([...Object.keys(base || {}), ...Object.keys(mine || {})])) {
    if (same(base?.[f], mine?.[f])) continue
    if (mine?.[f] === undefined) delete out[f]
    else out[f] = mine[f]
  }
  return out
}

// mergeItems puts an edit on top of a newer file without losing either side.
// base is the list the edit started from, mine the edited list and theirs the
// list now in the file (written by the assistant or another tab). Items are
// matched by itemKey:
//   - an item the person changed keeps their change, field by field;
//   - an item only the other writer changed keeps theirs;
//   - an item the person removed stays removed; one the other writer removed
//     and the person did not touch stays removed;
//   - an item either side added is kept;
//   - the order is the person's when they moved something, else the other
//     writer's, and an added item goes after the one that came before it.
export function mergeItems(base, mine, theirs) {
  const keyed = (list) => new Map(list.map(i => [itemKey(i), i]).filter(([k]) => k))
  const B = keyed(base)
  const M = keyed(mine)
  const T = keyed(theirs)
  const baseKeys = [...B.keys()]
  const mineKeys = [...M.keys()]
  const theirKeys = [...T.keys()]

  const commonMine = mineKeys.filter(k => B.has(k))
  const commonBase = baseKeys.filter(k => M.has(k))
  const moved = !same(commonMine, commonBase)

  const resolve = (k) => {
    const b = B.get(k)
    const m = M.get(k)
    const t = T.get(k)
    if (m && !b) return t ? mergeItem({}, m, t) : m // added by the person
    if (!m) return b ? null : t // removed by the person, or added by the other writer
    if (!t) return same(b, m) ? null : m // removed by the other writer, unless the person edited it
    return mergeItem(b, m, t)
  }

  const skeleton = moved ? mineKeys : theirKeys
  const result = []
  const placed = new Set()
  for (const k of skeleton) {
    const it = resolve(k)
    if (it) { result.push({ key: k, it }); placed.add(k) }
  }
  // The items the skeleton lacks: the other side's additions after a move,
  // the person's additions (or edits of an item the other writer removed)
  // otherwise.
  const extraOrder = moved ? theirKeys : mineKeys
  extraOrder.forEach((k, i) => {
    if (placed.has(k)) return
    const it = resolve(k)
    if (!it) return
    let at = 0
    for (let j = i - 1; j >= 0; j--) {
      const idx = result.findIndex(r => r.key === extraOrder[j])
      if (idx >= 0) { at = idx + 1; break }
    }
    result.splice(at, 0, { key: k, it })
    placed.add(k)
  })
  return result.map(r => r.it)
}

// mergeNav is mergeItems for the editor: base and theirs are the data of the
// file (as the editor loaded it, and as it is now), mine the rows and extras
// being saved. All three are written in full (every built-in entry listed), so
// an entry the file leaves out does not look like a removal.
export function mergeNav(baseData, mineRows, mineExtras, theirData, titles = GROUP_TITLES, pins = []) {
  const full = (items) => {
    const { rows, extras } = editorRows(items, titles, pins)
    return cleanRows(rows, extras, false)
  }
  const merged = mergeItems(full(readItems(baseData)), cleanRows(mineRows, mineExtras, false), full(readItems(theirData)))
  return collapseDefault(merged, merged.filter(i => !isKnown(i)), titles, pins)
}
