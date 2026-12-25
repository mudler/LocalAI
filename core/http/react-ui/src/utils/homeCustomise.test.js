import assert from 'node:assert/strict'
import test from 'node:test'

import {
  MAX_WIDGETS, canAddWidget, effectiveLayout, isCustomised, layoutPatch, machinePatch, moveWidgetBy, moveWidgetTo,
  sectionsAfter, setWidgetHidden, showAllWidgets, widgetRows, withOverlay,
} from './homeCustomise.js'
import { mergeSections, resolveSections, visibleWidgets } from './homeSections.js'
import { cleanWidgets } from './wellKnown.js'

const doc = (data) => ({ exists: true, version: 3, data })
const list = (id, extra = {}) => ({ id, type: 'list', title: id.toUpperCase(), source: `data/${id}.json`, ...extra })

test('the split layout turns the chats and the machine overview on', () => {
  assert.deepEqual(layoutPatch('split'), { recent: { shown: true, layout: 'split' }, machine: true })
  assert.deepEqual(layoutPatch('list'), { recent: { shown: true, layout: 'list' } })
  const sections = mergeSections({ recent: { shown: false } }, layoutPatch('split'))
  const r = resolveSections({ home: doc({ sections }), isAdmin: true, chatCount: 4 })
  assert.equal(r.recent.shown, true)
  assert.equal(r.recent.layout, 'split')
  assert.equal(r.machine, true)
})

test('turning the overview off puts split chats back to a strip, and leaves other layouts alone', () => {
  const split = resolveSections({ home: doc({ sections: { recent: { layout: 'split' }, machine: true } }), isAdmin: true })
  assert.deepEqual(machinePatch(false, split), { machine: false, recent: { layout: 'strip' } })
  const next = mergeSections({ recent: { layout: 'split' }, machine: true }, machinePatch(false, split))
  assert.deepEqual(next, { recent: { layout: 'strip' }, machine: false })
  const list = resolveSections({ home: doc({ sections: { recent: { layout: 'list' }, machine: true } }), isAdmin: true })
  assert.deepEqual(machinePatch(false, list), { machine: false })
  assert.deepEqual(machinePatch(true, list), { machine: true })
})

test('a split layout without the overview is drawn as a strip', () => {
  const edited = resolveSections({ home: doc({ sections: { recent: { layout: 'split' }, machine: false } }), isAdmin: true })
  assert.equal(effectiveLayout(edited), 'strip')
  const notAdmin = resolveSections({ home: doc({ sections: { recent: { layout: 'split' }, machine: true } }), isAdmin: false })
  assert.equal(effectiveLayout(notAdmin), 'strip')
  const ok = resolveSections({ home: doc({ sections: { recent: { layout: 'split' } } }), isAdmin: true, distributed: true })
  assert.equal(effectiveLayout(ok), 'split')
})

test('widget rows keep the order, mark hidden ones and count them all', () => {
  const home = doc({ widgets: [list('a'), list('b', { hidden: true }), { id: 'c', type: 'chats', title: 'Chats' }] })
  const rows = widgetRows(home)
  assert.deepEqual(rows.map(r => [r.id, r.type, r.hidden]), [['a', 'list', false], ['b', 'list', true], ['c', 'chats', false]])
  assert.equal(visibleWidgets(home).length, 2)
  assert.equal(canAddWidget(rows.length), true)
  assert.equal(canAddWidget(MAX_WIDGETS), false)
})

test('hiding a widget sets the flag, showing it removes the flag, and the rest stays', () => {
  const widgets = [list('a', { trigger: { every: '1h' } }), list('b')]
  const hidden = setWidgetHidden(widgets, 'a', true)
  assert.equal(hidden[0].hidden, true)
  assert.deepEqual(hidden[0].trigger, { every: '1h' })
  assert.equal(widgets[0].hidden, undefined, 'the input is not changed')
  const shown = setWidgetHidden(hidden, 'a', false)
  assert.equal('hidden' in shown[0], false)
  assert.deepEqual(setWidgetHidden(widgets, 'missing', true), widgets)
})

test('a hidden flag survives the shaping of a save', () => {
  const saved = cleanWidgets(setWidgetHidden([list('a'), list('b')], 'b', true))
  assert.deepEqual(saved.map(w => [w.id, w.hidden]), [['a', undefined], ['b', true]])
})

test('arrow keys move a widget one place and stop at the ends', () => {
  const w = [list('a'), list('b'), list('c')]
  assert.deepEqual(moveWidgetBy(w, 'b', -1).map(x => x.id), ['b', 'a', 'c'])
  assert.deepEqual(moveWidgetBy(w, 'b', 1).map(x => x.id), ['a', 'c', 'b'])
  assert.deepEqual(moveWidgetBy(w, 'a', -1).map(x => x.id), ['a', 'b', 'c'])
  assert.deepEqual(moveWidgetBy(w, 'c', 1).map(x => x.id), ['a', 'b', 'c'])
  assert.deepEqual(moveWidgetBy(w, 'zz', 1), w)
})

test('a drop moves a widget to the place of another', () => {
  const w = [list('a'), list('b'), list('c')]
  assert.deepEqual(moveWidgetTo(w, 'a', 'c').map(x => x.id), ['b', 'c', 'a'])
  assert.deepEqual(moveWidgetTo(w, 'c', 'a').map(x => x.id), ['c', 'a', 'b'])
  assert.deepEqual(moveWidgetTo(w, 'a', 'a').map(x => x.id), ['a', 'b', 'c'])
  assert.deepEqual(moveWidgetTo(w, 'a', 'nope'), w)
})

test('the overlay shows an unsaved change without touching the document', () => {
  const home = doc({ headline: 'Hi', widgets: [list('a')], sections: { machine: true } })
  const next = withOverlay(home, { sections: { machine: false }, widgets: [list('a', { hidden: true })] })
  assert.deepEqual(next.data.sections, { machine: false })
  assert.equal(next.data.widgets[0].hidden, true)
  assert.equal(next.data.headline, 'Hi')
  assert.equal(next.version, 3)
  assert.deepEqual(home.data.sections, { machine: true })
  assert.equal('sections' in withOverlay(home, { sections: null }).data, false)
  assert.equal(withOverlay(home, null), home)
  assert.equal(withOverlay(null, { sections: {} }), null)
})

test('a save carries null when no section is left', () => {
  assert.equal(sectionsAfter({ machine: true }, { machine: undefined }), null)
  assert.deepEqual(sectionsAfter({ machine: true }, { examples: true }), { machine: true, examples: true })
  assert.deepEqual(sectionsAfter(undefined, { recent: { layout: 'list' } }), { recent: { layout: 'list' } })
})

test('reset clears the flags and knows when there is nothing to reset', () => {
  const home = doc({ widgets: [list('a', { hidden: true }), list('b')], sections: { machine: true } })
  assert.equal(isCustomised(home), true)
  assert.equal(isCustomised(doc({ widgets: [list('a')] })), false)
  assert.equal(isCustomised(doc({ widgets: [list('a', { hidden: true })] })), true)
  assert.equal(isCustomised(doc({ sections: {} })), false)
  assert.equal(isCustomised(null), false)
  assert.deepEqual(showAllWidgets(widgetRows(home).length ? [list('a', { hidden: true }), list('b')] : []).map(w => 'hidden' in w), [false, false])
})
