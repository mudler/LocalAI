import assert from 'node:assert/strict'
import test from 'node:test'

import { resolveSections, visibleWidgets, mergeSections } from './homeSections.js'
import { cleanWidgets } from './wellKnown.js'

const home = (data) => ({ exists: true, data })
const base = { isAdmin: false, distributed: false, chatCount: 5 }

test('a new user gets the defaults', () => {
  const s = resolveSections({ ...base })
  assert.deepEqual({ recent: s.recent, machine: s.machine, shortcuts: s.shortcuts, pageArea: s.pageArea, examples: s.examples },
    { recent: { shown: true, layout: 'strip' }, machine: false, shortcuts: true, pageArea: true, examples: false })
  assert.equal(s.source.recent, 'default')
  assert.deepEqual(resolveSections(), resolveSections({}))
})

test('the machine overview is on for administrators in distributed mode only', () => {
  assert.equal(resolveSections({ ...base, isAdmin: true, distributed: true }).machine, true)
  assert.equal(resolveSections({ ...base, isAdmin: true, distributed: false }).machine, false)
  assert.equal(resolveSections({ ...base, isAdmin: false, distributed: true }).machine, false)
})

test('an explicit machine value wins for an administrator and never shows to others', () => {
  const on = home({ sections: { machine: true } })
  const off = home({ sections: { machine: false } })
  assert.equal(resolveSections({ ...base, isAdmin: true, home: on }).machine, true)
  assert.equal(resolveSections({ ...base, isAdmin: true, distributed: true, home: off }).machine, false)
  assert.equal(resolveSections({ ...base, isAdmin: false, home: on }).machine, false)
})

test('the examples show by default only for a user with no chats, and not while the count is unknown', () => {
  assert.equal(resolveSections({ chatCount: 0 }).examples, true)
  assert.equal(resolveSections({ chatCount: 3 }).examples, false)
  assert.equal(resolveSections({}).examples, false)
  assert.equal(resolveSections({ chatCount: undefined }).examples, false)
})

test('the examples follow the legacy seen flag, and an explicit value wins over it', () => {
  const seen = { home_examples: { hidden: '2026-10-30' } }
  assert.equal(resolveSections({ chatCount: 0, seen }).examples, false)
  assert.equal(resolveSections({ chatCount: 0, seen }).source.examples, 'legacy')
  assert.equal(resolveSections({ chatCount: 9, seen, home: home({ sections: { examples: true } }) }).examples, true)
  assert.equal(resolveSections({ chatCount: 0, home: home({ sections: { examples: false } }) }).examples, false)
})

test('recent chats are hidden by a chats widget (legacy), unless sections says otherwise', () => {
  const withChats = home({ widgets: [{ id: 'c', type: 'chats', title: 'Chats' }] })
  const r = resolveSections({ ...base, home: withChats })
  assert.equal(r.recent.shown, false)
  assert.equal(r.source.recent, 'legacy')
  const explicit = home({ widgets: [{ id: 'c', type: 'chats', title: 'Chats' }], sections: { recent: { shown: true } } })
  assert.equal(resolveSections({ ...base, home: explicit }).recent.shown, true)
  const other = home({ widgets: [{ id: 'l', type: 'list', title: 'L', source: 'a.json' }] })
  assert.equal(resolveSections({ ...base, home: other }).recent.shown, true)
})

test('a hidden chats widget still counts as the legacy signal', () => {
  const h = home({ widgets: [{ id: 'c', type: 'chats', title: 'Chats', hidden: true }] })
  assert.equal(resolveSections({ ...base, home: h }).recent.shown, false)
})

test('the recent layout is explicit, or strip when missing or not a layout', () => {
  for (const layout of ['strip', 'list', 'split']) {
    assert.equal(resolveSections({ home: home({ sections: { recent: { layout } } }) }).recent.layout, layout)
  }
  assert.equal(resolveSections({ home: home({ sections: { recent: { layout: 'grid' } } }) }).recent.layout, 'strip')
  assert.equal(resolveSections({ home: home({ sections: { recent: { layout: 'list' } } }) }).recent.shown, true)
  assert.equal(resolveSections({ home: home({ sections: { recent: 'list' } }) }).recent.layout, 'strip')
})

test('an empty saved shortcuts.json hides the shortcuts; a list or no file keeps them', () => {
  const empty = { exists: true, data: { shortcuts: [] } }
  assert.equal(resolveSections({ shortcutsDoc: empty }).shortcuts, false)
  assert.equal(resolveSections({ shortcutsDoc: empty }).source.shortcuts, 'legacy')
  assert.equal(resolveSections({ shortcutsDoc: { exists: true, data: { shortcuts: [{ label: 'A', prompt: 'a' }] } } }).shortcuts, true)
  assert.equal(resolveSections({ shortcutsDoc: { exists: false, data: null } }).shortcuts, true)
  assert.equal(resolveSections({ shortcutsDoc: empty, home: home({ sections: { shortcuts: true } }) }).shortcuts, true)
  assert.equal(resolveSections({ home: home({ sections: { shortcuts: false } }) }).shortcuts, false)
})

test('the page area is on, off by choice, and always off when the administrator turned it off', () => {
  assert.equal(resolveSections({}).pageArea, true)
  assert.equal(resolveSections({ home: home({ sections: { pageArea: false } }) }).pageArea, false)
  assert.equal(resolveSections({ pageAreaOff: true }).pageArea, false)
  assert.equal(resolveSections({ pageAreaOff: true, home: home({ sections: { pageArea: true } }) }).pageArea, false)
})

test('values of the wrong type are ignored, and the home data may be passed without its document', () => {
  assert.equal(resolveSections({ home: home({ sections: { shortcuts: 'no', machine: 1 } }) }).shortcuts, true)
  assert.equal(resolveSections({ home: home({ sections: [] }) }).pageArea, true)
  assert.equal(resolveSections({ home: { sections: { pageArea: false } } }).pageArea, false)
  assert.equal(resolveSections({ home: null }).pageArea, true)
})

test('visibleWidgets drops the hidden ones, keeps the order and the other keys', () => {
  const doc = home({ widgets: [
    { id: 'a', type: 'list', title: 'A', source: 'a.json', trigger: 't1' },
    { id: 'b', type: 'metric', title: 'B', source: 'b.json', hidden: true },
    { id: 'c', type: 'chats', title: 'C', hidden: false },
    { id: 'p', type: 'page', page: 'news', hidden: true },
  ] })
  const out = visibleWidgets(doc)
  assert.deepEqual(out.map(w => w.id), ['a', 'c'])
  assert.equal(out[0].trigger, 't1')
  assert.deepEqual(visibleWidgets(null), [])
  assert.deepEqual(visibleWidgets(home({})), [])
})

test('the layout editor keeps hidden: true and drops any other value', () => {
  const rows = [
    { id: 'a', type: 'list', title: 'A', source: 'a.json', hidden: true },
    { id: 'b', type: 'chats', title: 'B', hidden: false },
    { id: 'p', type: 'page', page: 'news', hidden: true },
    { id: 'x', type: 'addon', addon: 'foo', widget: 'bar', hidden: 'yes' },
  ]
  const out = cleanWidgets(rows)
  assert.deepEqual(out.map(w => w.hidden), [true, undefined, true, undefined])
})

test('mergeSections applies a patch without changing its input', () => {
  const cur = Object.freeze({ machine: true, recent: Object.freeze({ shown: true, layout: 'list' }) })
  assert.deepEqual(mergeSections(cur, { shortcuts: false }), { machine: true, recent: { shown: true, layout: 'list' }, shortcuts: false })
  assert.deepEqual(mergeSections(cur, { recent: { layout: 'split' } }).recent, { shown: true, layout: 'split' })
  assert.deepEqual(mergeSections(cur, { machine: undefined }), { recent: { shown: true, layout: 'list' } })
  assert.deepEqual(mergeSections(cur, { recent: { shown: undefined, layout: undefined } }), { machine: true })
  assert.deepEqual(mergeSections(undefined, { examples: false }), { examples: false })
})
