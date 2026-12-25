// The rules behind the Customize panel of Home. Pure functions, no React, no
// network: the panel, the page and the unit tests use the same ones. They build
// the values that a save of home.json carries (see homeSections.js for the
// storage and for how Home reads it back).
import { move, widgetList } from './wellKnown.js'
import { mergeSections } from './homeSections.js'

/** The most widgets home.json holds. A hidden widget still counts. */
export const MAX_WIDGETS = 12

/**
 * The layout Home draws for the recent chats. The split layout puts the chats
 * beside the machine overview, so without the overview it falls back to a strip.
 * @param {{recent: {layout: string}, machine: boolean}} resolved  from resolveSections
 * @returns {'strip' | 'list' | 'split'}
 */
export function effectiveLayout(resolved) {
  const layout = resolved?.recent?.layout || 'strip'
  return layout === 'split' && !resolved?.machine ? 'strip' : layout
}

/**
 * The `sections` patch for choosing a layout of the recent chats. Choosing the
 * split layout turns the machine overview on (it is the other half of the row)
 * and the chats on (a layout of hidden chats would do nothing).
 * @param {'strip' | 'list' | 'split'} layout
 */
export function layoutPatch(layout) {
  if (layout === 'split') return { recent: { shown: true, layout }, machine: true }
  return { recent: { shown: true, layout } }
}

/**
 * The `sections` patch for the machine overview switch. Turning it off while
 * the chats are split puts them back to a strip.
 * @param {boolean} on
 * @param {{recent: {layout: string}}} resolved  from resolveSections
 */
export function machinePatch(on, resolved) {
  if (on) return { machine: true }
  return resolved?.recent?.layout === 'split'
    ? { machine: false, recent: { layout: 'strip' } }
    : { machine: false }
}

/**
 * The rows of the widget list: one per widget of home.json, in order, hidden
 * ones included.
 * @param {Object} homeDoc  the home.json document
 * @returns {{id: string, type: string, title: string, hidden: boolean, page: string, addon: string, widget: string}[]}
 */
export function widgetRows(homeDoc) {
  return widgetList(homeDoc).map(w => ({
    id: w.id,
    type: w.type,
    title: w.title || '',
    hidden: w.hidden === true,
    page: typeof w.page === 'string' ? w.page : '',
    addon: typeof w.addon === 'string' ? w.addon : '',
    widget: typeof w.widget === 'string' ? w.widget : '',
  }))
}

/** Whether one more widget fits under the limit of home.json. */
export const canAddWidget = (count) => count < MAX_WIDGETS

/** The widgets with one shown or hidden. The other keys of each widget stay. */
export function setWidgetHidden(widgets, id, hidden) {
  return widgets.map(w => {
    if (w.id !== id) return w
    const next = { ...w }
    if (hidden) next.hidden = true
    else delete next.hidden
    return next
  })
}

/** The widgets with one moved by `delta` places (-1 up, +1 down). */
export function moveWidgetBy(widgets, id, delta) {
  const from = widgets.findIndex(w => w.id === id)
  if (from < 0) return widgets
  return move(widgets, from, Math.max(0, Math.min(widgets.length - 1, from + delta)))
}

/** The widgets with `fromId` moved to the place of `toId` (a drop). */
export function moveWidgetTo(widgets, fromId, toId) {
  const from = widgets.findIndex(w => w.id === fromId)
  const to = widgets.findIndex(w => w.id === toId)
  if (from < 0 || to < 0) return widgets
  return move(widgets, from, to)
}

/**
 * The widgets with every `hidden` flag cleared, for "Reset". The order stays:
 * the file does not remember an earlier one.
 */
export const showAllWidgets = (widgets) => widgets.map(w => {
  if (!('hidden' in w)) return w
  const next = { ...w }
  delete next.hidden
  return next
})

/**
 * The home.json document with an unsaved change on top, so the page can show
 * the change before the server answers.
 * @param {Object} doc      the document as the server gave it
 * @param {{sections?: Object|null, widgets?: Object[]}} [overlay]
 */
export function withOverlay(doc, overlay) {
  if (!doc || !overlay) return doc
  const data = { ...(doc.data || {}) }
  if ('sections' in overlay) {
    if (overlay.sections && Object.keys(overlay.sections).length > 0) data.sections = overlay.sections
    else delete data.sections
  }
  if ('widgets' in overlay) data.widgets = overlay.widgets
  return { ...doc, data }
}

/**
 * The values of a save for a change: `sections` as the merged object, or null
 * when nothing is left (null removes the key, back to the defaults).
 * @param {Object} sections  the current `sections` of home.json
 * @param {Object} patch     what mergeSections takes
 * @returns {Object|null}
 */
export function sectionsAfter(sections, patch) {
  const merged = mergeSections(sections, patch)
  return Object.keys(merged).length > 0 ? merged : null
}

/** Whether the person changed anything the Reset button would undo. */
export function isCustomised(homeDoc) {
  const data = homeDoc?.data
  const hasSections = !!data?.sections && Object.keys(data.sections).length > 0
  return hasSections || widgetList(homeDoc).some(w => w.hidden === true)
}
