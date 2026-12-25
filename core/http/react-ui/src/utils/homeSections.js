// Which sections of Home show, and which widgets. Pure rules, no React, no
// network, no DOM: the Home page, the Customize panel and the unit tests use
// the same functions.
//
// Storage (home.json, schema in the localai-workspace skill):
//   sections: {
//     recent?:    { shown?: boolean, layout?: 'strip' | 'list' | 'split' },
//     machine?:   boolean,
//     shortcuts?: boolean,
//     pageArea?:  boolean,
//     examples?:  boolean,
//   }
//   widgets[].hidden?: boolean   (a hidden widget stays in the file, is not
//                                 drawn, and still counts toward the limit of 12)
// Every key is optional. For each section the order is: an explicit value in
// `sections` wins, then the legacy signal that older files use, then the
// default. Old files need no migration.
import { widgetList, shortcutList } from './wellKnown.js'
import { examplesHidden } from './discovery.js'

/** @typedef {'strip' | 'list' | 'split'} RecentLayout */
/**
 * The effective sections for one user.
 * @typedef {Object} ResolvedSections
 * @property {{shown: boolean, layout: RecentLayout}} recent
 * @property {boolean} machine    The machine overview. Never true for a non-administrator.
 * @property {boolean} shortcuts
 * @property {boolean} pageArea   False when an administrator turned the page area off for everyone.
 * @property {boolean} examples
 * @property {Object<string, 'explicit' | 'legacy' | 'default'>} source  Where each value came from
 *   (keys: recent, layout, machine, shortcuts, pageArea, examples). The Customize panel can use
 *   it to offer "Reset" only for a value the user set.
 */

export const RECENT_LAYOUTS = ['strip', 'list', 'split']
export const DEFAULT_RECENT_LAYOUT = 'strip'
export const SECTION_KEYS = ['recent', 'machine', 'shortcuts', 'pageArea', 'examples']

const isBool = (v) => typeof v === 'boolean'
const isPlainObject = (v) => !!v && typeof v === 'object' && !Array.isArray(v)

// sectionsOf reads the `sections` object of a home.json document ({data}),
// or of its data, and returns {} when there is none.
function sectionsOf(home) {
  return isPlainObject(asDoc(home).data?.sections) ? asDoc(home).data.sections : {}
}

// asDoc accepts a home.json document ({exists, data}) or just its data.
const asDoc = (home) => (isPlainObject(home?.data) ? home : { data: isPlainObject(home) ? home : {} })

/**
 * resolveSections gives the effective sections of Home for a user.
 *
 * @param {Object} input
 * @param {Object} [input.home]          The home.json document ({exists, data}) or its data.
 * @param {Object} [input.shortcutsDoc]  The shortcuts.json document ({exists, data}). An empty
 *   saved list is the legacy way to hide the shortcuts.
 * @param {Object} [input.seen]          `seen` of user.json. `home_examples.hidden` is the
 *   legacy way to hide the examples.
 * @param {boolean} [input.isAdmin]
 * @param {boolean} [input.distributed]  The server is in distributed mode.
 * @param {number} [input.chatCount]     The chats the user has. Unknown (not a number) keeps the
 *   examples off, so they do not flash while the list loads.
 * @param {boolean} [input.pageAreaOff]  An administrator turned the page area off for everyone;
 *   that wins over the user's choice.
 * @returns {ResolvedSections}
 */
export function resolveSections({ home, shortcutsDoc, seen, isAdmin = false, distributed = false, chatCount, pageAreaOff = false } = {}) {
  const sections = sectionsOf(home)
  const source = {}
  const pick = (key, explicit, legacy, fallback) => {
    if (isBool(explicit)) { source[key] = 'explicit'; return explicit }
    if (legacy !== undefined) { source[key] = 'legacy'; return legacy }
    source[key] = 'default'
    return fallback
  }

  // Recent chats: a chats widget in home.json took their place, so it hides them.
  const recent = isPlainObject(sections.recent) ? sections.recent : {}
  const hasChatsWidget = widgetList(asDoc(home)).some(w => w.type === 'chats')
  const shown = pick('recent', recent.shown, hasChatsWidget ? false : undefined, true)
  const layoutOk = RECENT_LAYOUTS.includes(recent.layout)
  source.layout = layoutOk ? 'explicit' : 'default'
  const layout = layoutOk ? recent.layout : DEFAULT_RECENT_LAYOUT

  // Machine overview: only administrators ever see it.
  const machine = pick('machine', sections.machine, undefined, !!distributed) && !!isAdmin

  // Shortcuts: an empty saved shortcuts.json hides them.
  const list = shortcutList(shortcutsDoc, [])
  const shortcuts = pick('shortcuts', sections.shortcuts, list.fromFile && list.items.length === 0 ? false : undefined, true)

  // Page area: the administrator's switch wins over everything.
  const pageArea = pageAreaOff ? false : pick('pageArea', sections.pageArea, undefined, true)
  if (pageAreaOff) source.pageArea = 'legacy'

  // Examples: hidden through `seen` in user.json; by default only for a user
  // with no chats yet.
  const noChats = typeof chatCount === 'number' && chatCount === 0
  const examples = pick('examples', sections.examples, examplesHidden(seen) ? false : undefined, noChats)

  return { recent: { shown, layout }, machine, shortcuts, pageArea, examples, source }
}

/**
 * visibleWidgets gives the widgets of home.json that Home draws: all of them,
 * in order, except the ones with `hidden: true`.
 *
 * @param {Object} homeDoc  The home.json document ({data: {widgets}}).
 * @returns {Object[]}
 */
export function visibleWidgets(homeDoc) {
  return widgetList(homeDoc).filter(w => w.hidden !== true)
}

/**
 * mergeSections returns `sections` with `patch` applied, for a save of
 * home.json. Keys the patch does not name stay as they were, `recent` merges
 * one level down, and a key with `undefined` is removed (back to the default).
 * It does not change its arguments.
 *
 * @param {Object} [sections]  The current `sections` of home.json.
 * @param {Object} patch       For example {machine: true} or {recent: {layout: 'list'}}.
 * @returns {Object}
 */
export function mergeSections(sections, patch) {
  const out = { ...(isPlainObject(sections) ? sections : {}) }
  for (const [key, value] of Object.entries(isPlainObject(patch) ? patch : {})) {
    if (value === undefined) { delete out[key]; continue }
    if (key === 'recent' && isPlainObject(value)) {
      const recent = { ...(isPlainObject(out.recent) ? out.recent : {}) }
      for (const [k, v] of Object.entries(value)) {
        if (v === undefined) delete recent[k]
        else recent[k] = v
      }
      if (Object.keys(recent).length === 0) delete out.recent
      else out.recent = recent
      continue
    }
    out[key] = value
  }
  return out
}
