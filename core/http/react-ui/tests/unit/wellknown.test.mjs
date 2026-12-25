import test from 'node:test'
import assert from 'node:assert/strict'
import {
  createWellKnownApi, WellKnownError, fieldsFromSchema, checkField, changedValues, parseSource,
  shortcutList, cleanShortcuts, move, widgetList, cleanWidgets, widgetId, widgetData, sparkPath, formatMetric,
  createWellKnownStore, wellKnownPath, editMeetsChange, wellKnownProblem,
  backgroundImagePath, backgroundVideoPath, homeBackground, chatBackground, background, backgroundStyle, pageBackgroundStyle, backgroundVeil, BACKGROUND_KEYS,
} from '../../src/utils/wellKnown.js'

const reply = (status, body) => ({ ok: status >= 200 && status < 300, status, json: async () => body })

function api(handler) {
  const calls = []
  const fetch = async (url, init) => { calls.push({ url, init }); return handler(url, init) }
  return { api: createWellKnownApi({ fetch }), calls }
}

const personaSchema = {
  properties: {
    name: { type: 'string', title: 'Name', description: 'What the assistant calls itself.', maxLength: 80 },
    system_prompt: { type: 'string', title: 'System prompt', maxLength: 8000, 'x-ui': { widget: 'textarea' } },
    version: { type: 'integer', 'x-ui': { hidden: true } },
  },
}

test('well-known files: a save sends the version read in If-Match and only the values', async () => {
  const { api: a, calls } = api(() => reply(200, { name: 'persona', version: 4 }))
  await a.put('persona', { name: 'Ada' }, { version: 3 })
  assert.equal(calls[0].url, '/api/chats/wellknown/persona')
  assert.equal(calls[0].init.method, 'PUT')
  assert.equal(calls[0].init.headers['If-Match'], '"3"')
  assert.deepEqual(JSON.parse(calls[0].init.body), { values: { name: 'Ada' }, replace: false })
  await a.put('persona', {}, { version: 0 })
  assert.equal(calls[1].init.headers['If-Match'], '"0"', 'version 0 says the file must not exist yet')
  await a.put('persona', {})
  assert.equal(calls[2].init.headers['If-Match'], undefined)
  await a.get('widget-data', 'data/tasks.json')
  assert.equal(calls[3].url, '/api/chats/wellknown/widget-data?path=data%2Ftasks.json')
})

test('well-known files: a conflict keeps the current file, and a refused save keeps the schema errors', async () => {
  const { api: c } = api(() => reply(409, { error: { message: 'changed', type: 'conflict' }, current: { version: 9, data: { name: 'B' } } }))
  await assert.rejects(c.put('persona', { name: 'A' }, { version: 3 }), (e) => e instanceof WellKnownError && e.conflict && e.current.version === 9)
  const { api: v } = api(() => reply(400, { error: { message: 'bad' }, errors: ['name: too long'] }))
  await assert.rejects(v.put('persona', { name: 'x' }), (e) => e.status === 400 && e.errors[0] === 'name: too long' && !e.conflict)
})

test('well-known files: the schema gives the fields in order and hides what the form does not edit', () => {
  const f = fieldsFromSchema(personaSchema)
  assert.deepEqual(f.map(x => x.key), ['name', 'system_prompt'])
  assert.equal(f[0].label, 'Name')
  assert.equal(f[0].help, 'What the assistant calls itself.')
  assert.equal(f[1].widget, 'textarea')
  const ui = fieldsFromSchema({ properties: { theme: { enum: ['dark', 'light'] }, pinnedPages: { type: 'array' }, on: { type: 'boolean' } } })
  assert.deepEqual(ui.map(x => [x.key, x.widget]), [['theme', 'select'], ['on', 'checkbox']])
  assert.deepEqual(ui[0].options, ['dark', 'light'])
})

test('well-known files: a field is checked against its length, pattern and choices', () => {
  assert.equal(checkField({ maxLength: 3 }, 'abcd'), 'tooLong')
  assert.equal(checkField({ pattern: '^[a-z]+$' }, 'A1'), 'format')
  assert.equal(checkField({ options: ['dark'] }, 'blue'), 'format')
  assert.equal(checkField({ required: true }, ''), 'required')
  assert.equal(checkField({ maxLength: 3 }, ''), '')
})

test('well-known files: a save sends the changed fields, null for an emptied one, and never a key the form does not show', () => {
  const fields = fieldsFromSchema(personaSchema)
  const original = { name: 'Ada', system_prompt: 'be brief', x_mood: 'calm' }
  assert.deepEqual(changedValues(fields, original, { ...original, name: 'Bea' }), { name: 'Bea' })
  assert.deepEqual(changedValues(fields, original, { ...original, system_prompt: '' }), { system_prompt: null })
  assert.deepEqual(changedValues(fields, original, original), {})
  assert.deepEqual(changedValues(fields, {}, { name: 'Ada ' }), { name: 'Ada' })
})

test('well-known files: the source view accepts a JSON object only', () => {
  assert.deepEqual(parseSource('{"a":1}'), { value: { a: 1 } })
  assert.equal(parseSource('[1]').error, 'notObject')
  assert.equal(parseSource('{').error, 'notJson')
})

test('shortcuts: the starters are the defaults and shortcuts.json replaces them, even with an empty list', () => {
  const defaults = ['Explain how this works', 'Brainstorm ideas']
  const none = shortcutList({ exists: false, data: {} }, defaults)
  assert.equal(none.fromFile, false)
  assert.deepEqual(none.items.map(s => s.prompt), defaults)
  const mine = shortcutList({ exists: true, data: { shortcuts: [{ label: 'Plan', prompt: 'Plan my day', icon: 'calendar', send: true }, { label: '', prompt: 'x' }] } }, defaults)
  assert.equal(mine.fromFile, true)
  assert.deepEqual(mine.items, [{ label: 'Plan', prompt: 'Plan my day', icon: 'calendar', send: true }])
  assert.deepEqual(shortcutList({ exists: true, data: { shortcuts: [] } }, defaults).items, [])
  assert.equal(shortcutList({ exists: true, data: {} }, defaults).fromFile, false, 'a file without a list keeps the defaults')
})

test('shortcuts: the editor drops empty rows and empty keys, and moves rows', () => {
  assert.deepEqual(cleanShortcuts([{ label: ' Plan ', prompt: 'Plan my day', icon: '', send: false }, { label: '', prompt: '' }]), [{ label: 'Plan', prompt: 'Plan my day' }])
  assert.deepEqual(move(['a', 'b', 'c'], 0, 2), ['b', 'c', 'a'])
  assert.deepEqual(move(['a', 'b'], 0, -1), ['a', 'b'])
})

test('home widgets: home.json gives the widgets in order with unique ids, and the editor writes valid ones', () => {
  const list = widgetList({ data: { widgets: [{ id: 'a', type: 'list', title: 'Tasks', source: 'data/t.json' }, { id: 'a', type: 'chats', title: 'Chats' }, { type: 'clock', title: 'x' }] } })
  assert.deepEqual(list.map(w => [w.id, w.type]), [['a', 'list'], ['a-x', 'chats']])
  assert.equal(widgetId('Open tasks!', ['open-tasks']), 'open-tasks-2')
  assert.deepEqual(cleanWidgets([{ id: 'Bad Id', type: 'list', title: 'Open tasks', source: '/data/t.json' }, { type: 'chats', title: 'Last chats', source: 'x.json' }, { type: 'list', title: '' }]), [
    { id: 'open-tasks', type: 'list', title: 'Open tasks', source: 'data/t.json' },
    { id: 'last-chats', type: 'chats', title: 'Last chats' },
  ])
})

test('home widgets: a missing data file is empty, a broken one is stale or an error, never a crash', () => {
  assert.equal(widgetData(null).state, 'loading')
  assert.equal(widgetData({ exists: false, valid: true, data: {} }).state, 'empty')
  assert.equal(widgetData({ exists: true, valid: false, fallback: true, data: { items: [{ label: 'x' }] } }).state, 'stale')
  assert.equal(widgetData({ exists: true, valid: false, data: {} }).state, 'error')
  const ok = widgetData({ exists: true, valid: true, data: { items: [{ label: 'a' }, { nope: 1 }], value: 184000, series: [1, 'x', 2] } })
  assert.equal(ok.state, 'ok')
  assert.equal(ok.items.length, 1)
  assert.deepEqual(ok.series, [1, 2])
  assert.equal(formatMetric(184000), '184k')
  assert.match(sparkPath([1, 2, 3]), /^M0\.0,/)
  assert.equal(sparkPath([1]), '')
})

// A fake api for the store: get answers from `files`, put merges like the
// server and bumps the version, and every call can be held to order races.
function fakeApi(files = {}) {
  const calls = []
  const held = []
  const api = {
    get: async (name) => {
      calls.push(['get', name])
      const hold = held.shift()
      if (hold) await hold
      const f = files[name] || { version: 0, data: {} }
      return { name, version: f.version, exists: f.version > 0, data: { ...f.data } }
    },
    put: async (name, values, { version }) => {
      calls.push(['put', name, version])
      const f = files[name] || { version: 0, data: {} }
      if (version !== f.version) {
        throw Object.assign(new Error('changed'), { status: 409, conflict: true, current: { name, version: f.version, data: { ...f.data } } })
      }
      files[name] = { version: f.version + 1, data: { ...f.data, ...values } }
      return { name, version: files[name].version, exists: true, data: { ...files[name].data } }
    },
    revert: async (name) => api.get(name),
  }
  return { api, calls, files, hold: () => { let open; held.push(new Promise(r => { open = r })); return () => open() } }
}

test('well-known store: every reader of one file shares one copy, so a save shows everywhere at once', async () => {
  const { api, calls } = fakeApi({ shortcuts: { version: 1, data: { shortcuts: [] } } })
  const own = []
  const store = createWellKnownStore({ api, onOwnWrite: (p) => own.push(p) })
  let seen = 0
  const off = store.subscribe('shortcuts', undefined, () => { seen++ })
  await Promise.all([store.load('shortcuts'), store.load('shortcuts')])
  assert.equal(calls.filter(c => c[0] === 'get').length, 1, 'two readers at once read the file once')
  assert.equal(store.snapshot('shortcuts').doc.version, 1)

  const before = seen
  await store.save('shortcuts', { shortcuts: [{ label: 'a', prompt: 'a' }] })
  assert.deepEqual(calls.at(-1), ['put', 'shortcuts', 1], 'the save starts from the version every reader shows')
  assert.equal(store.snapshot('shortcuts').doc.version, 2)
  assert.ok(seen > before, 'the other readers are told')
  assert.deepEqual(own, ['LocalAI/shortcuts.json'], 'the feed is told this tab wrote the file, so its echo does not read it again')
  off()
})

test('well-known store: a read that started before a save does not bring back the older file', async () => {
  const { api, hold } = fakeApi({ ui: { version: 3, data: { theme: 'dark' } } })
  const store = createWellKnownStore({ api })
  await store.load('ui')
  const open = hold()
  const stale = store.load('ui')
  await store.save('ui', { theme: 'light' })
  open()
  await stale
  assert.equal(store.snapshot('ui').doc.version, 4)
  assert.equal(store.snapshot('ui').doc.data.theme, 'light')
  // A read asked for after the save does not join the stale one.
  await store.load('ui')
  assert.equal(store.snapshot('ui').doc.version, 4)
})

test('well-known store: files of other names and paths are kept apart', async () => {
  const { api } = fakeApi({ ui: { version: 2, data: { theme: 'dark' } } })
  const store = createWellKnownStore({ api })
  await store.load('ui')
  assert.equal(store.snapshot('ui').doc.version, 2)
  assert.equal(store.snapshot('home').doc, null)
  assert.equal(store.snapshot('widget-data', '/data/a.json').doc, null)
  assert.equal(wellKnownPath('widget-data', '/data/a.json'), 'data/a.json')
  assert.equal(wellKnownPath('ui'), 'LocalAI/ui.json', 'the settings files are in LocalAI/')
})

test('well-known conflict: a newer file that changed none of the edited keys can take the edit', () => {
  const base = { theme: 'dark', pinnedPages: [] }
  // A pin elsewhere changed pinnedPages only; the edit changes the theme.
  assert.equal(editMeetsChange({ theme: 'light' }, base, { theme: 'dark', pinnedPages: ['tasks'] }), false)
  // Someone else changed the theme too: the person must choose.
  assert.equal(editMeetsChange({ theme: 'light' }, base, { theme: 'system', pinnedPages: [] }), true)
  // A key the edit removes, which the other writer changed.
  assert.equal(editMeetsChange({ accent: null }, { accent: '#111111' }, { accent: '#222222' }), true)
  // Values compare by content, not identity.
  assert.equal(editMeetsChange({ theme: 'light' }, { later: { x: 1 } }, { later: { x: 1 } }), false)
  assert.equal(editMeetsChange({ later: { x: 2 } }, { later: { x: 1 } }, { later: { x: 3 } }), true)
})

test('the layout editor keeps the keys it does not show, such as the trigger of a widget', () => {
  const list = widgetList({ data: { widgets: [{ id: 'inbox', type: 'list', title: 'Inbox', source: 'data/i.json', trigger: 't1', note: 'kept' }] } })
  assert.equal(list[0].trigger, 't1')
  const out = cleanWidgets([{ ...list[0], title: 'Inbox this morning' }, { type: 'chats', title: 'Chats', trigger: 't2' }])
  assert.deepEqual(out[0], { id: 'inbox', type: 'list', title: 'Inbox this morning', source: 'data/i.json', trigger: 't1', note: 'kept' })
  assert.equal(out[1].trigger, undefined, 'a chats widget has no data file to feed')
  assert.deepEqual(widgetData({ exists: true, valid: true, data: { items: [], source: { kind: 'page', page: 'tasks' } } }).source, { kind: 'page', page: 'tasks' })
  assert.equal(widgetData({ exists: true, valid: true, data: { items: [], source: 'x' } }).source, null)
})

test('wellKnownProblem: a failed save is a plain sentence, with the server\'s words kept for Details', () => {
  const t = (k) => k
  assert.deepEqual(wellKnownProblem(new WellKnownError(400, { error: { message: 'the file does not match its schema: name: expected string' }, errors: ['name: expected string'] }), t),
    { message: 'wellKnown.saveInvalid', errors: ['name: expected string'] }, 'field errors go to Details, the schema wording does not reach the note')
  assert.deepEqual(wellKnownProblem(new WellKnownError(413, { error: { message: 'the file would be larger than 64 KiB' } }), t), { message: 'wellKnown.saveTooLarge', errors: [] })
  assert.deepEqual(wellKnownProblem(new WellKnownError(500, null), t), { message: 'wellKnown.saveFailed', errors: ['HTTP 500'] }, 'the raw message is a detail, not the sentence')
  assert.deepEqual(wellKnownProblem(new Error('network down'), t), { message: 'wellKnown.saveFailed', errors: ['network down'] })
  assert.deepEqual(wellKnownProblem(undefined, t), { message: 'wellKnown.saveFailed', errors: [] })
})

test('home background: a picture path is a relative path of a picture inside the home', () => {
  for (const ok of ['sky.png', 'Pictures/Sky.JPG', 'My pics/blue sky.webp', 'a/b/c.avif', 'x.gif', 'x.jpeg']) assert.equal(backgroundImagePath(ok), true, ok)
  const bad = ['', '/etc/a.png', '../a.png', 'a/../../b.png', 'a/./b.png', 'a//b.png', './a.png', 'https://example.com/a.png', 'data:image/png;base64,AAAA',
    'C:\\a.png', 'a\\b.png', 'a.png?x=1', 'a.png#x', 'notes.txt', 'drawing.svg', 'noext', 'a\n.png', 5, null, undefined, 'x'.repeat(401) + '.png']
  for (const b of bad) assert.equal(backgroundImagePath(b), false, String(b))
})

test('home background: only the valid parts of the value are used, with defaults and limits', () => {
  assert.equal(homeBackground(null), null)
  assert.equal(homeBackground({}), null)
  assert.equal(homeBackground({ homeBackground: 'red' }), null)
  assert.equal(homeBackground({ homeBackground: { color: 'red' } }), null)
  assert.equal(homeBackground({ homeBackground: { image: '../a.png' } }), null)
  assert.deepEqual(homeBackground({ homeBackground: { color: '#112233' } }), { color: '#112233', fit: 'cover', opacity: 1, blur: 0, overlay: 0 })
  const g = homeBackground({ homeBackground: { gradient: { from: '#000000', to: '#ffffff', angle: 999 } } })
  assert.deepEqual(g.gradient, { from: '#000000', to: '#ffffff', angle: 360 })
  assert.equal(g.overlay, 0.35)
  // A bad picture path is dropped, the colour next to it stays.
  const half = homeBackground({ homeBackground: { color: '#112233', image: '/etc/a.png', gradient: { from: 'url(x)', to: '#ffffff' } } })
  assert.deepEqual(half, { color: '#112233', fit: 'cover', opacity: 1, blur: 0, overlay: 0 })
  const img = homeBackground({ homeBackground: { image: 'a.png', fit: 'contain', opacity: 5, blur: 99.4, overlay: -1 } })
  assert.deepEqual(img, { image: 'a.png', fit: 'contain', opacity: 1, blur: 40, overlay: 0 })
  assert.equal(homeBackground({ homeBackground: { image: 'a.png' } }).overlay, 0.55)
})

test('home background: the layers stack picture, gradient, colour and the picture is served by the files API only', () => {
  assert.equal(backgroundStyle(null, () => ''), null)
  const urls = []
  const s = backgroundStyle(homeBackground({ homeBackground: { color: '#102030', gradient: { from: '#000000', to: '#ffffff', angle: 90 }, image: 'Pictures/a b.png', blur: 10, opacity: 0.5 } }), (p) => { urls.push(p); return `/api/chats/files/content?path=%2F${encodeURIComponent(p)}` })
  assert.deepEqual(urls, ['Pictures/a b.png'])
  assert.match(s.art.backgroundImage, /^url\("\/api\/chats\/files\/content\?path=%2FPictures%2Fa%20b\.png"\), linear-gradient\(90deg, #000000, #ffffff\)$/)
  assert.equal(s.art.backgroundSize, 'cover, cover')
  assert.equal(s.art.backgroundColor, '#102030')
  assert.equal(s.art.filter, 'blur(10px)')
  assert.equal(s.art.inset, '-20px')
  assert.equal(s.art.opacity, 0.5)
  assert.equal(s.scrim.opacity, 0.55)
})

test('home background: the schema field is an editable object and a save sends it whole, or null when emptied', () => {
  const schema = { properties: { theme: { enum: ['dark', 'light'] }, homeBackground: { type: 'object', 'x-ui': { widget: 'background' } }, extra: { type: 'object' } } }
  const f = fieldsFromSchema(schema)
  assert.deepEqual(f.map(x => [x.key, x.widget]), [['theme', 'select'], ['homeBackground', 'background']])
  const bg = { image: 'a.png', fit: 'cover' }
  assert.deepEqual(changedValues(f, { theme: 'dark' }, { theme: 'dark', homeBackground: bg }), { homeBackground: bg })
  assert.deepEqual(changedValues(f, { homeBackground: { ...bg } }, { homeBackground: { ...bg } }), {}, 'an equal object is not a change')
  assert.deepEqual(changedValues(f, { homeBackground: bg }, { homeBackground: {} }), { homeBackground: null })
  assert.deepEqual(changedValues(f, {}, { homeBackground: {} }), {})
  assert.equal(checkField(f[1], { image: 'a.png' }), '')
})

test('chat background: same shape as Home, read from its own key, with stronger veil defaults for a long read', () => {
  assert.deepEqual(BACKGROUND_KEYS, ['homeBackground', 'chatBackground', 'pageBackground'])
  assert.equal(chatBackground(null), null)
  assert.equal(chatBackground({ homeBackground: { color: '#112233' } }), null, 'the Home key is not the chat key')
  assert.equal(homeBackground({ chatBackground: { color: '#112233' } }), null, 'the chat key is not the Home key')
  assert.equal(chatBackground({ chatBackground: { image: '../a.png' } }), null)
  assert.deepEqual(chatBackground({ chatBackground: { color: '#112233' } }), { color: '#112233', fit: 'cover', opacity: 1, blur: 0, overlay: 0 })
  assert.equal(chatBackground({ chatBackground: { gradient: { from: '#000000', to: '#ffffff' } } }).overlay, 0.6)
  assert.equal(chatBackground({ chatBackground: { image: 'a.png' } }).overlay, 0.8)
  assert.equal(chatBackground({ chatBackground: { image: 'a.png', overlay: 0.2 } }).overlay, 0.2, 'a veil the file names wins')
  // The chat veil is never weaker than the one of Home, for any kind.
  for (const kind of ['image', 'gradient', 'color']) assert.ok(backgroundVeil('chatBackground', kind) >= backgroundVeil('homeBackground', kind), kind)
  // Both keys in one file are read apart.
  const both = { homeBackground: { color: '#111111' }, chatBackground: { color: '#222222' } }
  assert.equal(background(both, 'homeBackground').color, '#111111')
  assert.equal(background(both, 'chatBackground').color, '#222222')
  const st = backgroundStyle(chatBackground({ chatBackground: { image: 'a.png' } }), (p) => `/f/${p}`)
  assert.equal(st.scrim.opacity, 0.8)
})

test('chat background: both backgrounds are editable fields of ui.json and save apart', () => {
  const schema = { properties: { homeBackground: { type: 'object', 'x-ui': { widget: 'background' } }, chatBackground: { type: 'object', 'x-ui': { widget: 'background' } } } }
  const f = fieldsFromSchema(schema)
  assert.deepEqual(f.map(x => [x.key, x.widget]), [['homeBackground', 'background'], ['chatBackground', 'background']])
  const home = { color: '#111111' }
  assert.deepEqual(changedValues(f, { homeBackground: home }, { homeBackground: home, chatBackground: { image: 'a.png' } }), { chatBackground: { image: 'a.png' } })
  assert.deepEqual(changedValues(f, { homeBackground: home, chatBackground: { image: 'a.png' } }, { homeBackground: home, chatBackground: {} }), { chatBackground: null })
})

test('video background: a video path follows the picture rule with a video extension', () => {
  for (const ok of ['loop.mp4', 'Videos/Loop.WEBM', 'My videos/sea loop.mov', 'a/b/c.mp4']) assert.equal(backgroundVideoPath(ok), true, ok)
  const bad = ['', '/Videos/a.mp4', '../a.mp4', 'a/../../b.mp4', 'a/./b.mp4', 'a//b.mp4', './a.mp4', 'https://example.com/a.mp4', 'data:video/mp4;base64,AAAA',
    'C:\\a.mp4', 'a\\b.mp4', 'a.mp4?x=1', 'a.mp4#x', 'sky.png', 'clip.avi', 'noext', 'a\n.mp4', 5, null, undefined, 'x'.repeat(401) + '.mp4']
  for (const b of bad) assert.equal(backgroundVideoPath(b), false, String(b))
  assert.equal(backgroundImagePath('loop.mp4'), false, 'a video is not a picture')
  assert.equal(backgroundVideoPath('sky.png'), false, 'a picture is not a video')
})

test('video background: background() keeps a valid video, drops a bad one and uses the video veil', () => {
  assert.equal(homeBackground({ homeBackground: { video: '../a.mp4' } }), null)
  assert.equal(homeBackground({ homeBackground: { video: 'a.png' } }), null)
  const h = homeBackground({ homeBackground: { video: 'Videos/loop.mp4' } })
  assert.deepEqual(h, { video: 'Videos/loop.mp4', fit: 'cover', opacity: 1, blur: 0, overlay: 0.55 })
  assert.equal(chatBackground({ chatBackground: { video: 'Videos/loop.mp4' } }).overlay, 0.8)
  assert.equal(chatBackground({ chatBackground: { video: 'a.mp4', overlay: 0.1 } }).overlay, 0.1)
  // A bad video next to a good picture leaves the picture.
  assert.deepEqual(homeBackground({ homeBackground: { video: '/a.mp4', image: 'a.png' } }), { image: 'a.png', fit: 'cover', opacity: 1, blur: 0, overlay: 0.55 })
  // Both set: both are kept, the video wins the veil kind.
  const both = homeBackground({ homeBackground: { video: 'a.mp4', image: 'p.png', color: '#112233' } })
  assert.equal(both.video, 'a.mp4')
  assert.equal(both.image, 'p.png')
  for (const key of BACKGROUND_KEYS) assert.equal(backgroundVeil(key, 'video'), backgroundVeil(key, 'image'))
  assert.ok(backgroundVeil('chatBackground', 'video') >= backgroundVeil('homeBackground', 'video'))
})

test('video background: the video is served by the files API and the picture becomes its poster', () => {
  const url = (p) => `/f/${p}`
  const s = backgroundStyle(homeBackground({ homeBackground: { video: 'Videos/a.mp4', image: 'Pictures/p.png', fit: 'contain', blur: 5, opacity: 0.5 } }), url)
  assert.deepEqual(s.video, { src: '/f/Videos/a.mp4', poster: '/f/Pictures/p.png', fit: 'contain' })
  assert.equal(s.art.backgroundImage, undefined, 'the picture is not also drawn as a CSS layer')
  assert.equal(s.art.backgroundSize, undefined)
  assert.equal(s.art.opacity, 0.5)
  assert.equal(s.art.filter, 'blur(5px)')
  assert.equal(s.scrim.opacity, 0.55)
  const noPoster = backgroundStyle(homeBackground({ homeBackground: { video: 'a.mp4' } }), url)
  assert.equal(noPoster.video.poster, undefined)
  assert.equal(backgroundStyle(homeBackground({ homeBackground: { image: 'a.png' } }), url).video, undefined)
})

test('theme grain is optional and custom backgrounds retain their original appearance', () => {
  for (const key of BACKGROUND_KEYS) {
    const style = value => pageBackgroundStyle(value, key)
    assert.equal(style().theme, true)
    assert.equal(style().grain, 0.12)
    assert.equal(style({ grain: 0 }).texture, null)
    assert.equal(style({ plain: true }).theme, false)
    assert.equal(style({ plain: true }).texture, null)
    assert.equal(style({ color: '#112233' }).grain, 0)
    const gradient = { type: 'radial', from: '#112233', to: '#445566' }
    const radial = style({ gradient, grain: 2 })
    assert.equal(radial.grain, 1)
    assert.equal(radial.art.backgroundImage, 'radial-gradient(ellipse at center, #112233, #445566)')
    assert.equal(style({ gradient: { ...gradient, type: 'unexpected' } }).art.backgroundImage, 'linear-gradient(180deg, #112233, #445566)')
  }
})

test('store: a seeded copy shows before the read and is replaced by it', async () => {
  const fresh = { name: 'persona', data: { name: 'Fresh' }, version: 2 }
  const store = createWellKnownStore({ api: { get: async () => fresh } })
  store.seed('persona', undefined, { name: 'persona', data: { name: 'Old' }, version: 1 })
  assert.equal(store.snapshot('persona').doc.data.name, 'Old')
  assert.equal(store.snapshot('persona').loaded, false)
  await store.load('persona')
  assert.equal(store.snapshot('persona').doc.data.name, 'Fresh')
  assert.equal(store.snapshot('persona').loaded, true)
  store.seed('persona', undefined, { name: 'persona', data: { name: 'Older' } })
  assert.equal(store.snapshot('persona').doc.data.name, 'Fresh')
})

test('last seen: round trip, a broken value and another version read as nothing', async () => {
  const mem = new Map()
  globalThis.localStorage = { getItem: (k) => (mem.has(k) ? mem.get(k) : null), setItem: (k, v) => mem.set(k, v) }
  const { readLastSeen, writeLastSeen } = await import('../../src/utils/lastSeen.js')
  assert.equal(readLastSeen('branding'), null)
  writeLastSeen('branding', { instanceName: 'Acme' })
  assert.deepEqual(readLastSeen('branding'), { instanceName: 'Acme' })
  const key = [...mem.keys()][0]
  mem.set(key, '{not json')
  assert.equal(readLastSeen('branding'), null)
  mem.set(key, JSON.stringify({ v: 99, data: { instanceName: 'Acme' } }))
  assert.equal(readLastSeen('branding'), null)
  delete globalThis.localStorage
})
