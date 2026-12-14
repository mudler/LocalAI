// The pure rules of the Home widgets of add-ons. No React and no network.
//
// home.json only names an add-on and a widget of it. The file can be written
// by the person, the assistant or a page, so it carries no authority: what is
// drawn comes from the server's apps list of the signed-in person and from the
// declaration in the verified manifest. A name that matches neither draws one
// of the host's own messages.

import { invalidReason, usable } from './registryState.js'
import { localizedText } from '../components/addons/addonState.js'
import { WIDGET_SIZES } from '../utils/homeGrid.js'

export const ADDON_ID = /^[a-z][a-z0-9-]{0,63}$/
export const ADDON_WIDGET_ID = /^[a-z0-9][a-z0-9-]{0,39}$/
const COMPONENT = /^[A-Z][A-Za-z0-9]{0,63}$/
const MAX_WIDGETS = 4

const text = (decl, field, language) => localizedText({ titles: decl.titles, title: decl.title, descriptions: decl.descriptions, description: decl.description }, field, language)

function declOf(raw, language) {
  if (!raw || typeof raw !== 'object' || !ADDON_WIDGET_ID.test(String(raw.id)) || !COMPONENT.test(String(raw.component))) return null
  const sizes = WIDGET_SIZES.filter(s => Array.isArray(raw.sizes) && raw.sizes.includes(s))
  if (!sizes.includes(raw.defaultSize)) return null
  const title = text(raw, 'title', language)
  if (!title) return null
  return { id: raw.id, component: raw.component, title, description: text(raw, 'description', language), sizes, defaultSize: raw.defaultSize }
}

// The widgets an apps-list entry declares, in the viewer's language.
export function widgetDecls(app, language = 'en') {
  const list = app?.ui?.widgets
  if (!Array.isArray(list)) return []
  return list.slice(0, MAX_WIDGETS).map(w => declOf(w, language)).filter(Boolean)
}

export const widgetDecl = (app, id, language) => widgetDecls(app, language).find(w => w.id === id) || null

// What the layout editor offers: the widgets of the add-ons the viewer may use
// now. Reading the list loads no module.
export function widgetChoices(apps, { allowed = false, language = 'en' } = {}) {
  if (!allowed) return []
  const out = []
  for (const app of apps || []) {
    if (!usable(app)) continue
    const addonTitle = localizedText(app, 'title', language) || app.id
    for (const d of widgetDecls(app, language)) out.push({ ...d, key: `${app.id}:${d.id}`, addonId: app.id, addonTitle })
  }
  return out
}

// homeWidgetState says what Home draws for one widget of home.json:
//
//   loading   the list or the module is not here yet
//   ready     { Component, instance }
//   error     the module could not be loaded or lacks the component
//   off       the add-on is turned off
//   stopped   the add-on is on but does not run
//   removed   not installed, or the viewer may not use it
//   denied    the viewer may not use add-ons at all
//   gone      the add-on no longer declares this widget
export function homeWidgetState(w, { apps = [], instances = [], allowed = false, known = false, status = 'idle', language = 'en' } = {}) {
  if (!known) return { state: 'loading' }
  if (!allowed) return { state: 'denied' }
  if (status === 'idle') return { state: 'loading' }
  const app = (apps || []).find(a => a.id === w?.addon)
  if (!app) return { state: status === 'error' ? 'error' : 'removed' }
  const out = { app, addonTitle: localizedText(app, 'title', language) || app.id }
  if (!app.enabled) return { ...out, state: 'off' }
  if (app.state === 'failed') return { ...out, state: 'stopped' }
  if (!app.ui) return { ...out, state: app.hasUI === false ? 'gone' : 'stopped' }
  const decl = widgetDecl(app, w?.widget, language)
  if (!decl) return { ...out, state: 'gone' }
  out.decl = decl
  if (!usable(app)) return { ...out, state: 'error' }
  const instance = (instances || []).find(i => i.id === app.id)
  if (!instance) return { ...out, state: 'loading' }
  out.instance = instance
  // A withdrawn instance of a usable add-on is loaded again by the frame.
  if (instance.status === 'loading' || instance.status === 'unavailable') return { ...out, state: 'loading' }
  if (instance.status !== 'ready') return { ...out, state: 'error' }
  if (invalidReason(app, instance)) return { ...out, state: 'loading' }
  const Component = instance.components && Object.hasOwn(instance.components, decl.component) ? instance.components[decl.component] : null
  return Component ? { ...out, state: 'ready', Component } : { ...out, state: 'error' }
}
