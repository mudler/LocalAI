import test from 'node:test'
import assert from 'node:assert/strict'
import {
  mediaKind, formatDuration, itemFromEntry, itemsFromListings, withCurrent, filterItems, countFilters, pageOf, nextShown,
  PAGE_SIZE, leadTiles, moveIndex, gridKey, needsMore, choose, kindOfValue, selectedTileId, openDraft, setDraft,
  applyDraft, cancelDraft, isChanged, readMine, rememberMine, createLimiter, folderOf, currentFile, MINE_KEY,
} from '../../src/utils/backgroundPicker.js'

const file = (name, extra = {}) => ({ kind: 'file', name, path: `/Pictures/${name}`, size: 10, modified: '2026-12-01T10:00:00Z', ...extra })
const many = (n) => Array.from({ length: n }, (_, i) => itemFromEntry(file(`img-${String(i).padStart(3, '0')}.jpg`, { modified: new Date(2026, 0, 1 + (i % 28), i % 24).toISOString() })))

test('background picker: the kind comes from the extension, then the mime type, never from a question', () => {
  assert.equal(mediaKind('sky.PNG'), 'image')
  assert.equal(mediaKind('a.b.jpeg'), 'image')
  for (const n of ['x.webp', 'x.gif', 'x.avif']) assert.equal(mediaKind(n), 'image')
  for (const n of ['x.mp4', 'x.webm', 'x.MOV']) assert.equal(mediaKind(n), 'video')
  assert.equal(mediaKind('notes.txt'), '')
  assert.equal(mediaKind('clip.mkv'), '')
  assert.equal(mediaKind('photo', 'image/jpeg'), 'image')
  assert.equal(mediaKind('movie', 'video/quicktime'), 'video')
  // A known extension wins over a wrong mime type; an unknown one is not rescued.
  assert.equal(mediaKind('a.mp4', 'image/png'), 'video')
  assert.equal(mediaKind('a.txt', 'image/png'), '')
  assert.equal(folderOf('video'), '/Videos')
  assert.equal(folderOf('image'), '/Pictures')
})

test('background picker: durations read as 0:35 and 1:02:03', () => {
  assert.equal(formatDuration(35), '0:35')
  assert.equal(formatDuration(35.6), '0:36')
  assert.equal(formatDuration(0), '0:00')
  assert.equal(formatDuration(3723), '1:02:03')
  assert.equal(formatDuration(NaN), '')
  assert.equal(formatDuration(-1), '')
})

test('background picker: items keep only pictures and videos and store a path without a leading slash', () => {
  assert.equal(itemFromEntry({ kind: 'dir', name: 'Pictures', path: '/Pictures' }), null)
  assert.equal(itemFromEntry(file('notes.txt')), null)
  const i = itemFromEntry(file('lake.mp4', { path: '/Videos/lake.mp4' }), new Set(['Videos/lake.mp4']))
  assert.deepEqual({ id: i.id, path: i.path, kind: i.kind, folder: i.folder, mine: i.mine }, { id: 'Videos/lake.mp4', path: 'Videos/lake.mp4', kind: 'video', folder: 'Videos/', mine: true })
  const merged = itemsFromListings([{ entries: [file('a.jpg'), file('b.txt')] }, { entries: [file('a.jpg'), file('c.webm', { path: '/Videos/c.webm' })] }, undefined])
  assert.deepEqual(merged.map(x => x.id), ['Pictures/a.jpg', 'Videos/c.webm'])
})

test('background picker: the file a value names stays in the list even from another folder', () => {
  const items = many(3)
  assert.equal(withCurrent(items, { image: 'Pictures/img-001.jpg' }), items)
  const out = withCurrent(items, { video: 'Elsewhere/loop.mp4' })
  assert.equal(out.length, 4)
  assert.equal(out[0].id, 'Elsewhere/loop.mp4')
  assert.equal(out[0].kind, 'video')
  assert.equal(out[0].outside, true)
  assert.deepEqual(currentFile({ video: 'V/x.mp4', image: 'P/poster.jpg' }), { path: 'V/x.mp4', kind: 'video' })
  assert.equal(currentFile({}), null)
})

test('background picker: filters, search and sort', () => {
  const items = [
    itemFromEntry(file('alba.jpg', { modified: '2026-12-01T00:00:00Z' }), new Set(['Pictures/alba.jpg'])),
    itemFromEntry(file('Zeta.png', { modified: '2026-12-03T00:00:00Z' })),
    itemFromEntry(file('lago.mp4', { path: '/Videos/lago.mp4', modified: '2026-12-02T00:00:00Z' })),
  ]
  assert.deepEqual(filterItems(items).map(i => i.name), ['Zeta.png', 'lago.mp4', 'alba.jpg'])
  assert.deepEqual(filterItems(items, { sort: 'name' }).map(i => i.name), ['alba.jpg', 'lago.mp4', 'Zeta.png'])
  assert.deepEqual(filterItems(items, { filter: 'video' }).map(i => i.name), ['lago.mp4'])
  assert.deepEqual(filterItems(items, { filter: 'image', sort: 'name' }).map(i => i.name), ['alba.jpg', 'Zeta.png'])
  assert.deepEqual(filterItems(items, { filter: 'mine' }).map(i => i.name), ['alba.jpg'])
  assert.deepEqual(filterItems(items, { query: '  ZET ' }).map(i => i.name), ['Zeta.png'])
  assert.deepEqual(countFilters(items), { all: 3, image: 2, video: 1, mine: 1 })
})

test('background picker: 300 items load 48 at a time and never past the end', () => {
  const items = filterItems(many(300))
  let p = pageOf(items, PAGE_SIZE)
  assert.equal(PAGE_SIZE, 48)
  assert.deepEqual([p.shown, p.total, p.more], [48, 300, true])
  assert.equal(p.items.length, 48)
  let shown = p.shown
  let pages = 1
  while (p.more) { shown = nextShown(shown, items.length); p = pageOf(items, shown); pages++ }
  assert.equal(pages, 7)
  assert.deepEqual([p.shown, p.more, p.items.length], [300, false, 300])
  assert.equal(nextShown(300, 300), 300)
  assert.equal(pageOf([], 48).shown, 0)
})

test('background picker: the fixed tiles show for "all" without a search; upload stays unless searching', () => {
  assert.deepEqual(leadTiles({ filter: 'all', query: '' }).map(t => t.id), ['upload', 'theme', 'none', 'color', 'gradient'])
  assert.deepEqual(leadTiles({ filter: 'video', query: '' }).map(t => t.id), ['upload'])
  assert.deepEqual(leadTiles({ filter: 'all', query: ' sky' }), [])
})

test('background picker: arrow keys move through the grid and stop at the edges', () => {
  // 10 tiles in rows of 4: 0-3, 4-7, 8-9.
  assert.equal(moveIndex(0, 'ArrowRight', 4, 10), 1)
  assert.equal(moveIndex(9, 'ArrowRight', 4, 10), 9)
  assert.equal(moveIndex(0, 'ArrowLeft', 4, 10), 0)
  assert.equal(moveIndex(5, 'ArrowLeft', 4, 10), 4)
  assert.equal(moveIndex(1, 'ArrowDown', 4, 10), 5)
  assert.equal(moveIndex(6, 'ArrowDown', 4, 10), 6)
  assert.equal(moveIndex(5, 'ArrowUp', 4, 10), 1)
  assert.equal(moveIndex(2, 'ArrowUp', 4, 10), 2)
  assert.equal(moveIndex(3, 'Home', 4, 10), 0)
  assert.equal(moveIndex(3, 'End', 4, 10), 9)
  assert.equal(moveIndex(0, 'PageDown', 4, 10), 9)
  assert.equal(moveIndex(0, 'a', 4, 10), -1)
  assert.equal(moveIndex(0, 'ArrowRight', 4, 0), -1)
  assert.equal(moveIndex(50, 'ArrowLeft', 4, 10), 8)
})

test('background picker: keys of the grid choose, search or move; modified and typed keys are left alone', () => {
  const base = { index: 2, cols: 4, count: 10 }
  assert.deepEqual(gridKey({ ...base, key: 'ArrowRight' }), { move: 3 })
  assert.deepEqual(gridKey({ ...base, key: 'Enter' }), { choose: true })
  assert.deepEqual(gridKey({ ...base, key: ' ' }), { choose: true })
  assert.deepEqual(gridKey({ ...base, key: '/' }), { search: true })
  assert.equal(gridKey({ ...base, key: 'x' }), null)
  assert.equal(gridKey({ ...base, key: 'ArrowRight', mods: true }), null)
  assert.equal(gridKey({ ...base, key: '/', typing: true }), null)
  assert.equal(gridKey({ ...base, key: 'Enter', count: 0 }), null)
})

test('background picker: a move onto the last row asks for the next page only when one waits', () => {
  assert.equal(needsMore(44, 4, 48, true), true)
  assert.equal(needsMore(43, 4, 48, true), false)
  assert.equal(needsMore(47, 4, 48, false), false)
})

test('background picker: a choice sets one layer and keeps fit, opacity, blur, overlay, grain and unknown keys', () => {
  const tune = { fit: 'contain', opacity: 0.6, blur: 4, overlay: 0.3, grain: 0.2, x_future: 1 }
  const img = choose({ ...tune, video: 'Videos/old.mp4', image: 'Pictures/poster.jpg' }, { type: 'file', path: 'Pictures/sky.jpg', kind: 'image' })
  assert.deepEqual(img, { ...tune, image: 'Pictures/sky.jpg' })
  const vid = choose({ ...tune, image: 'Pictures/sky.jpg' }, { type: 'file', path: 'Videos/lake.mp4', kind: 'video' })
  assert.deepEqual(vid, { ...tune, video: 'Videos/lake.mp4' })
  // The same video again keeps its poster.
  const same = choose({ video: 'Videos/lake.mp4', image: 'Pictures/poster.jpg', blur: 2 }, { type: 'file', path: 'Videos/lake.mp4', kind: 'video' })
  assert.deepEqual(same, { blur: 2, video: 'Videos/lake.mp4', image: 'Pictures/poster.jpg' })
  assert.deepEqual(choose(tune, { type: 'theme' }), {})
  assert.deepEqual(choose(tune, { type: 'none' }), { plain: true })
  const fb = { color: '#112233', from: '#000000', to: '#ffffff' }
  assert.deepEqual(choose({ ...tune, image: 'a.png' }, { type: 'color' }, fb), { ...tune, color: '#112233' })
  assert.deepEqual(choose({ color: '#445566' }, { type: 'color' }, fb), { color: '#445566' })
  assert.deepEqual(choose({}, { type: 'gradient' }, fb), { gradient: { from: '#000000', to: '#ffffff', angle: 135 } })
  assert.deepEqual(choose(null, { type: 'file', path: 'Pictures/a.png', kind: 'image' }), { image: 'Pictures/a.png' })
})

test('background picker: the kind and the selected tile of a stored value', () => {
  assert.equal(kindOfValue({}), 'theme')
  assert.equal(kindOfValue({ plain: true }), 'none')
  assert.equal(kindOfValue({ color: '#fff' }), 'color')
  assert.equal(kindOfValue({ gradient: {} }), 'gradient')
  assert.equal(kindOfValue({ image: 'a.png' }), 'image')
  assert.equal(kindOfValue({ image: 'p.png', video: 'v.mp4' }), 'video')
  assert.equal(selectedTileId({ video: 'Videos/v.mp4', image: 'p.png' }), 'Videos/v.mp4')
  assert.equal(selectedTileId({ image: 'Pictures/a.png' }), 'Pictures/a.png')
  assert.equal(selectedTileId({ plain: true }), 'none')
  assert.equal(selectedTileId(undefined), 'theme')
})

test('background picker: Apply gives the draft, Cancel gives the first value back', () => {
  const first = { image: 'Pictures/a.png', blur: 3 }
  let s = openDraft(first)
  assert.equal(isChanged(s), false)
  s = setDraft(s, choose(s.draft, { type: 'file', path: 'Videos/b.mp4', kind: 'video' }))
  s = setDraft(s, { ...s.draft, blur: 9 })
  assert.equal(isChanged(s), true)
  assert.deepEqual(applyDraft(s), { blur: 9, video: 'Videos/b.mp4' })
  assert.deepEqual(cancelDraft(s), first)
  assert.equal(cancelDraft(s), first)
  assert.deepEqual(openDraft(undefined).draft, {})
})

test('background picker: the uploads of this browser are remembered for the Mine filter', () => {
  const mem = new Map()
  const storage = { getItem: k => (mem.has(k) ? mem.get(k) : null), setItem: (k, v) => mem.set(k, v) }
  assert.equal(readMine(storage).size, 0)
  rememberMine(storage, ['/Pictures/a.png', 'Videos/b.mp4'])
  assert.deepEqual([...readMine(storage)].sort(), ['Pictures/a.png', 'Videos/b.mp4'])
  mem.set(MINE_KEY, '{not json')
  assert.equal(readMine(storage).size, 0)
  assert.equal(readMine(null).size, 0)
  const broken = { getItem: () => { throw new Error('no') }, setItem: () => { throw new Error('no') } }
  assert.equal(readMine(broken).size, 0)
  assert.equal(rememberMine(broken, ['x.png']).has('x.png'), true)
})

test('background picker: the poster limiter runs three jobs at once and keeps the order of the rest', async () => {
  const lim = createLimiter(3)
  const started = []
  const gates = []
  const jobs = Array.from({ length: 5 }, (_, i) => lim.run(() => { started.push(i); return new Promise(r => gates.push(() => r(i))) }))
  await new Promise(r => setTimeout(r, 0))
  assert.deepEqual(started, [0, 1, 2])
  assert.deepEqual(lim.stats(), { running: 3, waiting: 2 })
  gates[0]()
  await new Promise(r => setTimeout(r, 0))
  assert.deepEqual(started, [0, 1, 2, 3])
  gates.slice(1).forEach((g, i) => setTimeout(g, i))
  while (gates.length < 5) await new Promise(r => setTimeout(r, 1))
  gates.forEach(g => g())
  assert.deepEqual(await Promise.all(jobs), [0, 1, 2, 3, 4])
  assert.deepEqual(lim.stats(), { running: 0, waiting: 0 })
})
