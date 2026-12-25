// The model behind the background picker: what a file is, how the list is
// filtered, sorted and paged, how the keys move through the grid, and how a
// choice turns into the value that ui.json keeps. Pure helpers, so the node
// unit tests load them. The stored format is the one of BackgroundField:
// a home-relative path in `image` or `video`, plus fit, opacity, blur,
// overlay and grain.
import { compareNames, extOf } from './fileBrowser.js'

export const PAGE_SIZE = 48
// The folders of the Files workspace the picker lists. It never walks deeper.
export const FOLDERS = ['/Pictures', '/Videos']
export const MINE_KEY = 'localai.background.mine'
export const FADE_MS = 220

const IMAGE_EXT = /^(png|jpe?g|webp|gif|avif)$/
const VIDEO_EXT = /^(mp4|webm|mov)$/
const MIME_KIND = [[/^image\/(png|jpe?g|webp|gif|avif)$/i, 'image'], [/^video\/(mp4|webm|quicktime)$/i, 'video']]

// mediaKind says whether a file can be a background and which kind it is:
// 'image', 'video' or '' (not usable). The extension decides; the mime type
// of a file the browser hands over (a drop, a file input) is the fallback for
// a name without a known extension. The person is never asked.
export function mediaKind(name, mime = '') {
  const ext = extOf(name)
  if (IMAGE_EXT.test(ext)) return 'image'
  if (VIDEO_EXT.test(ext)) return 'video'
  if (!ext) for (const [re, kind] of MIME_KIND) if (re.test(mime)) return kind
  return ''
}

// The folder that keeps an uploaded file of a kind.
export const folderOf = (kind) => (kind === 'video' ? '/Videos' : '/Pictures')

// formatDuration writes seconds as 0:35 or 1:02:03. Unknown gives ''.
export function formatDuration(seconds) {
  if (!Number.isFinite(seconds) || seconds < 0) return ''
  const total = Math.round(seconds)
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const two = (n) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${two(m)}:${two(s)}` : `${m}:${two(s)}`
}

const stripSlash = (p) => String(p || '').replace(/^\/+/, '')

// itemFromEntry turns a row of the files list into a picker item, or null for
// a folder or a file that is not a picture or a video. id and path are the
// home-relative path that the background stores.
export function itemFromEntry(entry, mine = new Set()) {
  if (!entry || entry.kind !== 'file') return null
  const kind = mediaKind(entry.name)
  if (!kind) return null
  const path = stripSlash(entry.path)
  return {
    id: path,
    path,
    name: entry.name,
    kind,
    size: entry.size || 0,
    modified: entry.modified ? Date.parse(entry.modified) || 0 : 0,
    folder: path.includes('/') ? path.slice(0, path.lastIndexOf('/') + 1) : '',
    mine: mine.has(path),
  }
}

// itemsFromListings merges the listings of the folders (each { entries }), and
// drops a path that two listings both name.
export function itemsFromListings(listings, mine = new Set()) {
  const seen = new Set()
  const out = []
  for (const l of listings) {
    for (const e of l?.entries || []) {
      const item = itemFromEntry(e, mine)
      if (item && !seen.has(item.id)) { seen.add(item.id); out.push(item) }
    }
  }
  return out
}

// The value of a background tells which file it names: the video first (the
// image beside a video is its poster), then the picture.
export function currentFile(value) {
  if (typeof value?.video === 'string' && value.video) return { path: value.video, kind: 'video' }
  if (typeof value?.image === 'string' && value.image) return { path: value.image, kind: 'image' }
  return null
}

// withCurrent puts the file the background names at the top of the list when
// the folders do not hold it (it lives somewhere else), so the choice stays
// visible and selectable.
export function withCurrent(items, value) {
  const cur = currentFile(value)
  if (!cur || items.some(i => i.id === cur.path)) return items
  const name = cur.path.slice(cur.path.lastIndexOf('/') + 1)
  return [{ id: cur.path, path: cur.path, name, kind: mediaKind(name) || cur.kind, size: 0, modified: Number.MAX_SAFE_INTEGER, folder: cur.path.includes('/') ? cur.path.slice(0, cur.path.lastIndexOf('/') + 1) : '', mine: false, outside: true }, ...items]
}

export const FILTERS = ['all', 'image', 'video', 'mine']
export const SORTS = ['recent', 'name']

// filterItems keeps what the filter and the search ask for, then orders it:
// recent (newest first) or by name. Ties fall back to the name.
export function filterItems(items, { query = '', filter = 'all', sort = 'recent' } = {}) {
  const q = query.trim().toLowerCase()
  const out = items.filter((i) => {
    if (filter === 'image' && i.kind !== 'image') return false
    if (filter === 'video' && i.kind !== 'video') return false
    if (filter === 'mine' && !i.mine) return false
    return !q || i.name.toLowerCase().includes(q)
  })
  out.sort(sort === 'name'
    ? (a, b) => compareNames(a.name, b.name) || compareNames(a.id, b.id)
    : (a, b) => (b.modified - a.modified) || compareNames(a.name, b.name) || compareNames(a.id, b.id))
  return out
}

// countFilters gives the number of items of each filter, for the labels.
export function countFilters(items) {
  return {
    all: items.length,
    image: items.filter(i => i.kind === 'image').length,
    video: items.filter(i => i.kind === 'video').length,
    mine: items.filter(i => i.mine).length,
  }
}

// pageOf returns the first `shown` items and what is left to show.
export function pageOf(items, shown) {
  const n = Math.max(0, Math.min(shown, items.length))
  return { items: items.slice(0, n), shown: n, total: items.length, more: n < items.length }
}

// nextShown is the count after "show more": one more page, never past the end.
export const nextShown = (shown, total) => Math.min(total, shown + PAGE_SIZE)

// The tiles before the files: the upload tile, then the four fixed choices.
// The fixed choices only show for "all" with no search; the upload tile shows
// unless a search is running.
export function leadTiles({ filter, query }) {
  const searching = query.trim() !== ''
  const tiles = []
  if (!searching) tiles.push({ type: 'upload', id: 'upload' })
  if (!searching && filter === 'all') {
    for (const id of ['theme', 'none', 'color', 'gradient']) tiles.push({ type: 'special', id })
  }
  return tiles
}

// moveIndex is the arrow-key move through a grid of `count` tiles in rows of
// `cols`. Left and Right step by one, Up and Down by a row, Home and End go to
// the ends. A move past an edge stays where it is. It returns the new index,
// or -1 when the key is not a move.
export function moveIndex(index, key, cols, count) {
  if (count <= 0) return -1
  const c = Math.max(1, cols)
  const last = count - 1
  const at = Math.min(Math.max(index, 0), last)
  switch (key) {
    case 'ArrowRight': return Math.min(last, at + 1)
    case 'ArrowLeft': return Math.max(0, at - 1)
    case 'ArrowDown': return at + c <= last ? at + c : at
    case 'ArrowUp': return at - c >= 0 ? at - c : at
    case 'Home': return 0
    case 'End': return last
    case 'PageDown': return Math.min(last, at + c * 3)
    case 'PageUp': return Math.max(0, at - c * 3)
    default: return -1
  }
}

// gridKey is what a key press does in the grid. It returns one of
//   { move: index }  the focus goes to a tile (and more files load when it
//                    sits on the last row of what is shown)
//   { choose: true } the tile in focus is chosen
//   { search: true } the search box takes the focus
//   null             the key is not for the grid
// A key typed in a text field is never taken, except Escape-free arrows from
// the search box going down into the grid (see searchKey).
export function gridKey({ key, index, cols, count, typing = false, mods = false }) {
  if (mods) return null
  if (typing) return null
  if (key === '/') return { search: true }
  if (key === 'Enter' || key === ' ') return count > 0 ? { choose: true } : null
  const to = moveIndex(index, key, cols, count)
  return to < 0 ? null : { move: to }
}

// searchKey is the key of the search box: Down (or Enter) leads into the grid.
export const searchKey = (key) => key === 'ArrowDown'

// needsMore says whether a move to `index` should load another page: the grid
// shows `count` tiles in rows of `cols` and more files are waiting.
export function needsMore(index, cols, count, more) {
  return more && index >= count - Math.max(1, cols)
}

// ---- The choice and its value -------------------------------------------------

const LAYERS = ['plain', 'color', 'gradient', 'image', 'video']

// tuning keeps what is not a layer: fit, opacity, blur, overlay, grain and any
// key this picker does not know, so a change of picture keeps the settings.
function tuning(value, keep = []) {
  return Object.fromEntries(Object.entries(value || {}).filter(([k]) => !LAYERS.includes(k) || keep.includes(k)))
}

// choose returns the value after a choice, without touching the tuning:
//   { type: 'theme' }                         the theme canvas ({})
//   { type: 'none' }                          a plain page
//   { type: 'color', color }                  a flat colour
//   { type: 'gradient', gradient }            two colours
//   { type: 'file', path, kind }              a picture or a video
// Choosing the video the value already names keeps its poster picture.
export function choose(value, choice, fallback = {}) {
  const v = value && typeof value === 'object' && !Array.isArray(value) ? value : {}
  switch (choice.type) {
    case 'theme': return {}
    case 'none': return { plain: true }
    case 'color': return { ...tuning(v), color: choice.color || v.color || fallback.color }
    case 'gradient': return { ...tuning(v), gradient: choice.gradient || v.gradient || { from: fallback.from, to: fallback.to, angle: 135 } }
    case 'file':
      if (choice.kind === 'video') return { ...tuning(v), video: choice.path, ...(v.video === choice.path && v.image ? { image: v.image } : {}) }
      return { ...tuning(v), image: choice.path }
    default: return v
  }
}

// kindOfValue is the kind of choice a stored value is, for the card and the
// selection mark: theme, none, color, gradient, image or video.
export function kindOfValue(v) {
  if (v?.video) return 'video'
  if (v?.image) return 'image'
  if (v?.gradient) return 'gradient'
  if (v?.color) return 'color'
  return v?.plain ? 'none' : 'theme'
}

// selectedTileId is the id of the tile that shows the choice as selected.
export function selectedTileId(value) {
  const kind = kindOfValue(value)
  if (kind === 'video') return value.video
  if (kind === 'image') return value.image
  return kind
}

// The draft of the sheet: the value the person is trying. Nothing reaches the
// field until apply; cancel gives the first value back.
export function openDraft(value) {
  return { initial: value || {}, draft: value || {} }
}
export function setDraft(state, draft) {
  return { ...state, draft }
}
export const applyDraft = (state) => state.draft
export const cancelDraft = (state) => state.initial
export const isChanged = (state) => JSON.stringify(state.draft) !== JSON.stringify(state.initial)

// The set of the paths the person uploaded from the picker, for the "Mine"
// filter. It is kept in this browser only.
export function readMine(storage) {
  try {
    const list = JSON.parse(storage?.getItem(MINE_KEY) || '[]')
    return new Set(Array.isArray(list) ? list.filter(p => typeof p === 'string') : [])
  } catch { return new Set() }
}
export function rememberMine(storage, paths) {
  const set = readMine(storage)
  for (const p of paths) set.add(stripSlash(p))
  // A long list is cut at the oldest names.
  const list = [...set].slice(-500)
  try { storage?.setItem(MINE_KEY, JSON.stringify(list)) } catch { /* private mode: the filter just starts empty */ }
  return new Set(list)
}

// createLimiter runs at most `max` jobs at once; the rest wait in order. A job
// is a function that returns a promise.
export function createLimiter(max) {
  let running = 0
  const queue = []
  const pump = () => {
    while (running < max && queue.length) {
      const entry = queue.shift()
      running++
      Promise.resolve().then(entry.job).then(entry.resolve, entry.reject).finally(() => { running--; pump() })
    }
  }
  return {
    run(job) {
      return new Promise((resolve, reject) => { queue.push({ job, resolve, reject }); pump() })
    },
    stats: () => ({ running, waiting: queue.length }),
  }
}
