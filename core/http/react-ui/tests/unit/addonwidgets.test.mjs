import test from 'node:test'
import assert from 'node:assert/strict'
import { homeWidgetState, widgetChoices, widgetDecls } from '../../src/addons/homeWidgets.js'
import { declaredComponents } from '../../src/addons/slots.js'
import { cleanWidgets, widgetList, withoutWidget } from '../../src/utils/wellKnown.js'
import { contentUnits, unitsKey, widgetSize, widgetUnits } from '../../src/utils/homeGrid.js'

const decl = (over = {}) => ({
  id: 'overview', component: 'OverviewWidget', title: 'Overview', titles: { en: 'Overview', it: 'Panoramica' },
  description: 'What is new.', sizes: ['m', 'l'], defaultSize: 'l', ...over,
})
const ENTRY = '/api/addons/notes/assets/x/ui.js'
const app = (over = {}) => ({
  id: 'notes', title: 'Notes', generation: 3, enabled: true, state: 'running', hasUI: true,
  ui: { entry: ENTRY, sdk: { min: 1, max: 2 }, pages: ['home'], widgets: [decl()] }, ...over,
})
const Overview = () => null
const instance = (over = {}) => ({ id: 'notes', generation: 3, entry: ENTRY, status: 'ready', components: { OverviewWidget: Overview }, ...over })
const w = (over = {}) => ({ id: 'n', type: 'addon', addon: 'notes', widget: 'overview', ...over })
const view = (over = {}) => ({ apps: [app()], instances: [instance()], allowed: true, known: true, status: 'ready', ...over })

test('a widget declaration is read with its localized text and refused when it breaks a rule', () => {
  assert.equal(widgetDecls(app(), 'it')[0].title, 'Panoramica')
  assert.deepEqual(widgetDecls(app(), 'en')[0].sizes, ['m', 'l'])
  for (const bad of [{ id: 'Bad' }, { component: 'lower' }, { component: '__proto__' }, { sizes: [] }, { sizes: ['s'] }, { defaultSize: 'xl' }, { title: '', titles: undefined }]) {
    assert.deepEqual(widgetDecls(app({ ui: { ...app().ui, widgets: [decl(bad)] } })), [], JSON.stringify(bad))
  }
  assert.equal(widgetDecls(app({ ui: { ...app().ui, widgets: ['a', 'b', 'c', 'd', 'e'].map(id => decl({ id })) } })).length, 4)
})

test('widget components are among the names a module may supply', () => {
  assert.ok(declaredComponents(app().ui).has('OverviewWidget'))
  assert.equal(declaredComponents({ widgets: [decl({ component: 'constructor' })] }).size, 0)
})

test('the editor offers only the widgets of add-ons the viewer may use now', () => {
  assert.deepEqual(widgetChoices([app()], { allowed: true }).map(c => c.key), ['notes:overview'])
  assert.deepEqual(widgetChoices([app()], { allowed: false }), [])
  for (const over of [{ enabled: false }, { state: 'failed' }, { ui: undefined }]) {
    assert.deepEqual(widgetChoices([app(over)], { allowed: true }), [])
  }
})

test('a widget is drawn only from the apps list and a ready instance that supplies its component', () => {
  const state = (widget, over) => homeWidgetState(widget, view(over)).state
  assert.equal(state(w()), 'ready')
  assert.equal(homeWidgetState(w(), view()).Component, Overview)
  assert.equal(state(w(), { known: false }), 'loading')
  assert.equal(state(w(), { status: 'idle' }), 'loading')
  assert.equal(state(w(), { allowed: false }), 'denied')
  assert.equal(state(w({ addon: 'other' })), 'removed')
  assert.equal(state(w({ addon: undefined })), 'removed')
  assert.equal(state(w(), { apps: [], status: 'error' }), 'error')
  assert.equal(state(w(), { apps: [app({ enabled: false })] }), 'off')
  assert.equal(state(w(), { apps: [app({ state: 'failed' })] }), 'stopped')
  assert.equal(state(w(), { apps: [app({ ui: undefined })] }), 'stopped')
  assert.equal(state(w({ widget: 'nope' })), 'gone')
  assert.equal(state(w({ widget: '__proto__' })), 'gone')
  assert.equal(state(w(), { instances: [] }), 'loading')
  assert.equal(state(w(), { instances: [instance({ status: 'unavailable' })] }), 'loading')
  assert.equal(state(w(), { instances: [instance({ status: 'error' })] }), 'error')
  assert.equal(state(w(), { instances: [instance({ status: 'stale' })] }), 'error')
  assert.equal(state(w(), { instances: [instance({ generation: 2 })] }), 'loading')
  assert.equal(state(w(), { instances: [instance({ components: {} })] }), 'error')
})

test('an add-on widget takes its own size when the widget offers it, else the default', () => {
  const d = { sizes: ['m', 'l'], defaultSize: 'l' }
  assert.equal(widgetSize(w(), undefined, d), 'l')
  assert.equal(widgetSize(w({ size: 'm' }), undefined, d), 'm')
  assert.equal(widgetSize(w({ size: 's' }), undefined, d), 'l')
  assert.equal(widgetSize(w({ size: 's' })), 's')
  assert.equal(widgetSize(w()), 'm')
})

test('an add-on widget is as high as the content it reports', () => {
  assert.equal(contentUnits('addon', { px: 40 }), 1)
  assert.equal(contentUnits('addon', { px: 200 }), 2)
  assert.equal(contentUnits('addon', { px: 1000 }), 8)
  assert.equal(widgetUnits(w(), { [unitsKey(w())]: 2 }, 0), 2)
  assert.notEqual(unitsKey(w({ id: '' })), unitsKey(w({ id: '', widget: 'other' })))
})

test('home.json keeps an add-on widget, its optional title and the keys the editor does not know', () => {
  const doc = { data: { widgets: [w({ extra: 1 }), w({ id: 'm', title: 'Mine', size: 's' })] } }
  const rows = widgetList(doc)
  assert.equal(rows.length, 2)
  assert.deepEqual(cleanWidgets(rows), [w({ extra: 1 }), w({ id: 'm', title: 'Mine', size: 's' })])
  assert.deepEqual(cleanWidgets([w({ id: '', title: '' })]), [w({ id: 'overview' })])
  assert.deepEqual(cleanWidgets([w({ addon: '../x' }), w({ widget: '' })]), [])
})

test('removing a widget leaves every other entry of the file as it was', () => {
  const raw = [{ id: 'a', type: 'list', title: 'A', source: 'data/a.json' }, { type: 'future' }, w({ id: 'a' }), w({ id: 'b' })]
  // The second "a" is listed as a-x, as widgetList names it.
  assert.deepEqual(withoutWidget({ data: { widgets: raw } }, 'a-x'), [raw[0], raw[1], raw[3]])
  assert.deepEqual(withoutWidget({ data: { widgets: raw } }, 'missing'), raw)
})
