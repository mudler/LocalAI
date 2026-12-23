// The host SDK: the only object an add-on UI module receives. It is an
// allowlist of wrappers over the host, never a window onto it. This file has
// no JSX and no host imports so the node unit tests drive it directly; the
// shell supplies the real host services (see hostServices.jsx).
//
// Everything an add-on can do is bound to its own identity and installed
// generation. After `signal` aborts (disabled, updated, crashed, uninstalled,
// the page closed) every service refuses, and the host server denies a stale
// generation anyway, so a copy of old code that stays in memory can do nothing.

import { remindersRequest } from './remindersCalls.js'
import { resourceOperationId, resourceRequest } from './resourceCalls.js'
import { userSettingsRequest } from './userSettingsCalls.js'
import { addonSetupAddress, subscribeSetup, validSetupRole } from './setupEvents.js'
import { pickOptions } from '../components/places/placesModel.js'
import { addonShareClient } from '../components/share/shareClients.js'

export const SDK_VERSION = 2

// Semantic icon names an add-on may draw. The host Icon wrapper falls back to a
// neutral glyph for any other name, so a module cannot probe the sprite.
export const ICON_NAMES = Object.freeze([
  'puzzle', 'file', 'file-text', 'folder', 'table', 'database', 'search', 'plus', 'minus', 'close', 'check',
  'check-circle', 'alert-circle', 'warning', 'info', 'edit', 'trash', 'download', 'upload', 'refresh',
  'settings', 'list', 'grid', 'chart-line', 'clock', 'calendar', 'tag', 'star', 'link', 'external-link',
  'copy', 'eye', 'lock', 'user', 'users', 'message', 'sparkles', 'chevron-down', 'chevron-up', 'chevron-right',
  'arrow-left', 'arrow-right', 'chart-bar', 'circle-dot', 'clipboard', 'code', 'cube', 'filter-off', 'gender',
  'globe', 'headphones', 'help-circle', 'mic', 'play', 'plug-off', 'save', 'shield', 'smile', 'waveform',
  'camera', 'stop', 'circle', 'image', 'spinner', 'user-shield', 'mask',
  // Drawn by the Studio and Talk add-ons.
  'boxes', 'compass', 'gauge', 'ghost', 'git-branch', 'images', 'key', 'layers', 'maximize', 'memory', 'music',
  'pencil', 'repeat', 'server', 'sliders', 'square-dashed', 'store', 'undo', 'video', 'volume', 'palette', 'phone',
  'columns', 'chevron-left',
])

// Theme tokens as stable semantic names. Values are CSS custom properties of
// the host theme, valid in the add-on's own scoped style sheet.
export const THEME_TOKENS = Object.freeze({
  text: 'var(--dk-text)',
  // --dk-text-muted never existed: the muted text of the host is --dk-muted.
  muted: 'var(--dk-muted)',
  surface: 'var(--dk-card)',
  inset: 'var(--dk-inset)',
  edge: 'var(--dk-edge)',
  hover: 'var(--dk-hover)',
  accent: 'var(--dk-accent)',
  accentText: 'var(--dk-accent-text)',
  accentWash: 'var(--dk-accent-wash)',
  onAccent: 'var(--dk-on-accent)',
  okText: 'var(--dk-ok-text)',
  okWash: 'var(--dk-ok-wash)',
  warnText: 'var(--dk-warn-text)',
  warnWash: 'var(--dk-warn-wash)',
  errorText: 'var(--dk-error-text)',
  errorWash: 'var(--dk-error-wash)',
  space1: 'var(--dk-space-1, 4px)',
  space2: 'var(--dk-space-2, 8px)',
  space3: 'var(--dk-space-3, 12px)',
  space4: 'var(--dk-space-4, 16px)',
  space5: 'var(--dk-space-5, 20px)',
  space6: 'var(--dk-space-6, 24px)',
  radius: 'var(--dk-radius-1)',
  radiusSmall: 'var(--dk-radius-1)',
  radiusMedium: 'var(--dk-radius-2)',
  textMeta: 'var(--dk-text-12)',
  textSmall: 'var(--dk-text-13)',
  textBody: 'var(--dk-text-15)',
  fontBody: 'var(--dk-font-body)',
  fontMono: 'var(--dk-font-mono)',
})

export class AddonSdkError extends Error {
  constructor(code, message) {
    super(message || code)
    this.name = 'AddonSdkError'
    this.code = code
  }
}

// sdkAccepts is the compatibility check run before an add-on is activated.
export function sdkAccepts(range, version = SDK_VERSION) {
  return Number.isInteger(range?.min) && Number.isInteger(range?.max)
    && range.min >= 1 && range.max >= range.min && version >= range.min && version <= range.max
}

export function addonPrefix(addonId) {
  return `/app/addons/${encodeURIComponent(addonId)}`
}

const SEGMENT = /^[A-Za-z0-9._~-]{1,64}$/
const QUERY = /^[A-Za-z0-9._~%&=+,:@-]{0,512}$/

// resolveSubpath turns an address an add-on asked for into a page and a rest
// path under its own prefix, or null. Absolute addresses, traversal, other
// schemes, fragments and undeclared pages never resolve.
export function resolveSubpath(input, pages) {
  if (typeof input !== 'string' || input.length === 0 || input.length > 512) return null
  let text = input
  let search = ''
  const q = text.indexOf('?')
  if (q >= 0) {
    search = text.slice(q + 1)
    text = text.slice(0, q)
    if (!QUERY.test(search)) return null
  }
  if (text.startsWith('/')) text = text.slice(1)
  if (text === '' || text.length > 256) return null
  const segments = text.split('/')
  if (segments.length > 8) return null
  for (const s of segments) {
    if (!SEGMENT.test(s) || s === '.' || s === '..') return null
  }
  if (!Array.isArray(pages) || !pages.includes(segments[0])) return null
  return { page: segments[0], rest: segments.slice(1).join('/'), path: segments.join('/'), search }
}

// Core routes an add-on page may call. The add-on calls them with the signed-in
// user's own session, through the same authentication and authorization as any
// browser request, so it can do nothing the user cannot. These prefixes are
// refused: the add-on gateway has its own identity-bound typed calls, the auth
// routes hold account credentials, and the sharing routes (of the kinds, and of
// the folders of a home) change who may use a resource, which only the person
// decides in the host's Share dialog.
const CORE_DENIED = ['/api/addons', '/api/auth', '/api/shares', '/api/chats/files/shares']

// sharingRoute says whether a decoded, lower-case API path makes a resource
// shareable: the share action of an agent, a binding or a collection, whose
// last segment is "share".
function sharingRoute(segments) {
  const parts = segments.filter((s, i) => i > 0 && s !== '')
  return parts[0] === 'api' && parts.length >= 3 && parts[parts.length - 1] === 'share'
}

export function coreRequestUrl(path, basePath = '') {
  if (typeof path !== 'string' || path.length === 0 || path.length > 2048) return null
  if (!path.startsWith('/') || path.startsWith('//') || path.includes('\\')) return null
  // A browser would fold dot segments, written plain or as %2e, and strip tabs
  // and newlines. Work on the raw text so none of that can hide a segment.
  if (/[\u0000-\u0020\u007f]/.test(path)) return null
  const hash = path.indexOf('#')
  const noHash = hash >= 0 ? path.slice(0, hash) : path
  const q = noHash.indexOf('?')
  const pathname = q >= 0 ? noHash.slice(0, q) : noHash
  const search = q >= 0 ? noHash.slice(q) : ''
  // Decode every segment. The denied prefixes are compared on the decoded path,
  // so /api/%61ddons/apps is refused. An encoded slash or backslash in the
  // first two segments (the namespace) can hide a boundary from that check, so
  // it is refused there; later it is a legitimate identifier (a%2Fb).
  const segments = pathname.split('/')
  const decodedSegments = []
  for (let i = 0; i < segments.length; i++) {
    let decoded
    try { decoded = decodeURIComponent(segments[i]) } catch { return null }
    if (decoded === '.' || decoded === '..') return null
    if (i <= 2 && (decoded.includes('/') || decoded.includes('\\'))) return null
    decodedSegments.push(decoded)
  }
  const lower = decodedSegments.join('/').toLowerCase()
  if (CORE_DENIED.some(p => lower === p || lower.startsWith(`${p}/`))) return null
  if (sharingRoute(lower.split('/'))) return null
  return `${basePath}${pathname}${search}`
}

const APP_PATH = /^\/app(?:\/[A-Za-z0-9._~%-]+)*\/?$/
const APP_QUERY = /^[A-Za-z0-9._~%&=+,:@/-]{0,1024}$/

// isAddonEntry says that an address is an add-on and nothing more: no tab of
// the host's page and no request for its setup.
export function isAddonEntry(address) {
  const m = /^\/app\/addons\/[a-z][a-z0-9-]{0,63}\/?(\?[^#]*)?(#.*)?$/.exec(address)
  if (!m) return false
  const query = new URLSearchParams(m[1] || '')
  return !query.has('tab') && !query.has('setup')
}

// appAddress returns an address of the web app (/app/..., with an optional
// query and hash) or null. Dot segments, other schemes and API routes never pass.
export function appAddress(input) {
  if (typeof input !== 'string' || input.length === 0 || input.length > 2048) return null
  let rest = input
  let hash = ''
  const h = rest.indexOf('#')
  if (h >= 0) { hash = rest.slice(h); rest = rest.slice(0, h) }
  if (hash && !/^#[A-Za-z0-9._~%-]{0,128}$/.test(hash)) return null
  let query = ''
  const q = rest.indexOf('?')
  if (q >= 0) { query = rest.slice(q); rest = rest.slice(0, q) }
  if (query && !APP_QUERY.test(query.slice(1))) return null
  if (!APP_PATH.test(rest)) return null
  for (const segment of rest.split('/')) {
    let decoded
    try { decoded = decodeURIComponent(segment) } catch { return null }
    if (decoded === '.' || decoded === '..' || decoded.includes('/') || decoded.includes('\\')) return null
  }
  return `${rest}${query}${hash}`
}

// An operation identifier is a namespace name to the owner: it starts with a
// letter and holds lower-case letters, digits and hyphens. A bare UUID that
// starts with a digit is refused, so the prefix is part of the identifier.
function newOperationId() {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return `op-${c.randomUUID()}`
  return 'op-' + Math.random().toString(16).slice(2) + Date.now().toString(16)
}

// One signal that aborts when either input does.
function anySignal(a, b) {
  if (!b) return a
  const ctl = new AbortController()
  const abort = (s) => () => ctl.abort(s.reason)
  for (const s of [a, b]) {
    if (s.aborted) { ctl.abort(s.reason); break }
    s.addEventListener('abort', abort(s), { once: true })
  }
  return ctl.signal
}

// createHostSDK builds the object one add-on module receives.
//
//   addonId, generation   the identity this SDK is bound to
//   signal                aborted by the shell when the add-on is withdrawn
//   pages                 the declared page ids (navigation stays inside them)
//   bindings              instance callbacks supplied by the shell: navigate,
//                         notify, setDirty, openLayer, current
//   host                  the host services (React, components, theme, ...)
// SETUP_ASK_GAP_MS is the least time between two asks to open the setup, so
// an add-on cannot keep the person from its page.
const SETUP_ASK_GAP_MS = 2000

export function createHostSDK({ addonId, generation, signal, pages = [], bindings = {}, host } = {}) {
  if (!addonId || !Number.isInteger(generation) || generation < 1 || !signal || !host || !host.React) {
    throw new AddonSdkError('invalid_sdk', 'The host SDK needs an add-on, a generation, a signal and host services')
  }
  const { React } = host
  const disposers = []
  let disposed = false
  let dirty = false
  const bundles = new Map()
  let lastSetupAsk = 0

  const alive = () => {
    if (disposed || signal.aborted) throw new AddonSdkError('withdrawn', 'This add-on was withdrawn')
  }
  const runDisposers = () => {
    if (disposed) return
    disposed = true
    for (const fn of disposers.splice(0).reverse()) {
      try { fn() } catch { /* a failing disposer never blocks the others */ }
    }
    bundles.clear()
  }
  if (signal.aborted) runDisposers()
  else signal.addEventListener('abort', runDisposers, { once: true })

  const subscribeGuard = (subscribe) => (fn) => {
    alive()
    if (typeof fn !== 'function') throw new TypeError('A listener must be a function')
    const off = subscribe(fn)
    let done = false
    const stop = () => { if (!done) { done = true; try { off && off() } catch { /* ignore */ } } }
    disposers.push(stop)
    return stop
  }

  // Wrappers are created once per SDK so React sees a stable component type.
  // React 19 passes `ref` to a function component as a plain prop, so a ref
  // reaches the wrapped component and a host widget that exposes a handle
  // (the model picker) stays usable.
  const wrap = (Component, fixed) => {
    if (!Component) return undefined
    const Wrapped = (props) => React.createElement(Component, { ...props, ...fixed })
    Wrapped.displayName = `Addon(${Component.displayName || Component.name || 'Component'})`
    return Wrapped
  }
  const ui = {}
  for (const [name, Component] of Object.entries(host.components || {})) {
    ui[name] = wrap(Component, {})
  }
  // What the viewer of this host can do beyond its first views, so that a page
  // can tell a host that draws a PDF from one that shows a download card.
  if (ui.ArtifactViewer) ui.artifactViewerPdf = true
  // Shared hooks of the host, exposed as the host's own functions. They run in
  // the host's React, so a hook of an add-on page and a hook of a core page are
  // the same code.
  const hooks = {}
  for (const [name, fn] of Object.entries(host.hooks || {})) {
    if (typeof fn === 'function') hooks[name] = fn
  }
  // What the add-on may know about the signed-in user: the role and the
  // feature flags the host already shows in its own UI. The server still
  // decides every call.
  const viewer = Object.freeze({
    isAdmin: () => host.viewer?.isAdmin?.() === true,
    hasFeature: (name) => host.viewer?.hasFeature?.(String(name)) === true,
  })
  const known = new Set(ICON_NAMES)
  const Icon = (props) => {
    const name = known.has(props?.name) ? props.name : 'puzzle'
    const style = props?.style && typeof props.style === 'object' ? props.style : undefined
    return React.createElement(host.Icon, { name, size: props?.size, title: props?.title, spin: props?.spin === true, className: props?.className, style })
  }
  Icon.displayName = 'AddonIcon'

  const translate = (key, fallback, vars) => {
    const lang = String(host.language?.() || 'en')
    const order = [lang, lang.split('-')[0], 'en']
    let text
    for (const l of order) {
      const bundle = bundles.get(l)
      if (bundle && typeof bundle[key] === 'string') { text = bundle[key]; break }
    }
    if (text === undefined) text = typeof fallback === 'string' ? fallback : String(key)
    if (vars && typeof vars === 'object') {
      text = text.replace(/\{\{\s*([A-Za-z0-9_]+)\s*\}\}/g, (m, name) => (name in vars ? String(vars[name]) : m))
    }
    return text
  }

  const callApi = async (kind, request, options) => {
    alive()
    const body = {
      operationId: options?.operationId || newOperationId(),
      addonId,
      generation,
      action: request.action,
      arguments: request.arguments === undefined ? {} : request.arguments,
    }
    if (request.resourceId) body.resourceId = String(request.resourceId)
    const merged = anySignal(signal, options?.signal)
    return host.api[kind](body, merged)
  }

  const issuedFiles = new Set()

  // The resource management of this add-on: its own resources, sharing,
  // the conversation selection and the changes a person makes in its pages.
  // Each call is bound to this add-on and generation and is shaped by the
  // host (resourceCalls.js); the host server decides every one.
  const resourceCall = async (op, params, options) => {
    alive()
    const body = { ...params, op, addonId, generation }
    // A malformed call is refused here, before the host sees it.
    resourceRequest(body)
    return host.api.resource(body, anySignal(signal, options?.signal))
  }
  // The settings this add-on declared for the signed-in person (manifest
  // userSettings). The host keeps the answers and validates every write against
  // the declaration; this binding reaches only this add-on's own settings. A
  // write is the person's own action from their browser session.
  const userSettingsCall = async (call, options) => {
    alive()
    const body = { ...call, addonId }
    // A malformed call is refused here, before the host sees it.
    userSettingsRequest(body)
    return host.api.userSettings(body, anySignal(signal, options?.signal))
  }
  const userSettings = Object.freeze({
    // Resolves to { settings: [{ key, values, default, value }] }.
    get: (options) => userSettingsCall({ op: 'get' }, options),
    set: (key, value, options) => userSettingsCall({ op: 'set', key: text(key), value: text(value) }, options),
  })
  // The person's reminders for one resource of this add-on.
  const reminderCall = async (call, options) => {
    alive()
    const body = { ...call, addonId }
    // A malformed call is refused here, before the host sees it.
    remindersRequest(body)
    return host.api.reminderSettings(body, anySignal(signal, options?.signal))
  }
  const operation = (options) => (typeof options?.operationId === 'string' && options.operationId ? options.operationId : resourceOperationId())
  const text = (v) => (typeof v === 'string' ? v : '')
  const resources = {
    list: (options) => resourceCall('list', {}, options),
    create: (spec, options) => resourceCall('create', { arguments: spec?.arguments, operationId: operation(options) }, options),
    rename: (resourceId, spec, options) => resourceCall('rename', { resourceId, name: text(spec?.name), revision: spec?.revision, operationId: operation(options) }, options),
    remove: (resourceId, spec, options) => resourceCall('delete', { resourceId, confirm: text(spec?.confirm), revision: spec?.revision, operationId: operation(options) }, options),
    // One data or schema change by the person's own action. The host
    // checks the role, the declared tool, the revision and the receipt.
    apply: (resourceId, spec, options) => resourceCall('apply', { resourceId, tool: text(spec?.tool), arguments: spec?.arguments, revision: spec?.revision, operationId: operation(options) }, options),
    operation: (resourceId, kind, operationId, options) => resourceCall('status', { resourceId, kind, operationId }, options),
    grants: (resourceId, options) => resourceCall('grants', { resourceId }, options),
    setGrant: (resourceId, userId, role, options) => resourceCall('grant-set', { resourceId, userId, role, operationId: operation(options) }, options),
    revokeGrant: (resourceId, userId, options) => resourceCall('grant-revoke', { resourceId, userId, operationId: operation(options) }, options),
    searchUsers: (resourceId, query, options) => resourceCall('users', { resourceId, query, limit: options?.limit }, options),
    // The resource a conversation works on. Chat tool calls that name no
    // resource use it; the owner authorizes it again on every use.
    selection: Object.freeze({
      get: (conversationId, options) => resourceCall('selection-get', { conversationId }, options),
      set: (conversationId, resourceId, options) => resourceCall('selection-put', { conversationId, resourceId }, options),
      clear: (conversationId, options) => resourceCall('selection-clear', { conversationId }, options),
    }),
  }
  // The client of sdk.ui.ShareDialog for one resource of this add-on: the
  // four grant calls above, bound to the resource.
  resources.shareClient = (resourceId) => addonShareClient(resources, String(resourceId))
  Object.freeze(resources)

  const notify = (kind) => (message) => {
    if (disposed || signal.aborted) return
    bindings.notify?.(kind, String(message).slice(0, 500))
  }

  const layer = (kind) => (spec) => {
    alive()
    if (!spec || typeof spec !== 'object') throw new TypeError('A layer needs a spec')
    if (typeof spec.render !== 'function') throw new TypeError('A layer needs a render function')
    const handle = bindings.openLayer?.(kind, {
      title: String(spec.title || '').slice(0, 200),
      description: spec.description === undefined ? undefined : String(spec.description).slice(0, 500),
      render: spec.render,
      onClose: typeof spec.onClose === 'function' ? spec.onClose : undefined,
      wide: spec.wide === true,
    })
    if (handle && typeof handle.close === 'function') disposers.push(handle.close)
    return handle || { close() {} }
  }

  const core = Object.freeze({
    // fetch for a core route, with the user's own session. No token, cookie
    // value or header of the add-on's choosing reaches the request, and the
    // call ends when the add-on is withdrawn.
    async fetch(path, init = {}) {
      alive()
      const url = coreRequestUrl(path, host.basePath || '')
      if (!url) throw new AddonSdkError('invalid_path', 'An add-on may call only same-origin core API paths')
      const headers = new Headers(init.headers || {})
      headers.delete('authorization')
      headers.delete('cookie')
      // The confirmation header says that the person acts in their own tab.
      // Add-on code is not the person, so it never carries one.
      headers.delete('x-localai-confirm')
      return (host.fetch || globalThis.fetch)(url, {
        method: init.method,
        headers,
        body: init.body,
        signal: anySignal(signal, init.signal),
        credentials: 'same-origin',
        mode: 'same-origin',
        redirect: 'error',
        cache: 'no-store',
      })
    },
  })
  const sdk = {
    version: SDK_VERSION,
    addonId,
    generation,
    signal,
    React,
    ui: Object.freeze(ui),
    hooks: Object.freeze(hooks),
    viewer,
    core,
    Icon,
    iconNames: ICON_NAMES,
    theme: Object.freeze({
      tokens: THEME_TOKENS,
      mode: () => String(host.theme?.mode?.() || 'light'),
      subscribe: subscribeGuard((fn) => host.theme?.subscribe?.(fn)),
    }),
    locale: Object.freeze({
      language: () => String(host.language?.() || 'en'),
      subscribe: subscribeGuard((fn) => host.subscribeLanguage?.(fn)),
      // Bundles stay in this SDK and are dropped with it.
      define(language, bundle) {
        alive()
        if (typeof language !== 'string' || !bundle || typeof bundle !== 'object') throw new TypeError('A bundle is a map of text')
        const clean = {}
        for (const [k, v] of Object.entries(bundle)) if (typeof v === 'string') clean[k] = v
        bundles.set(language, { ...(bundles.get(language) || {}), ...clean })
      },
      t: translate,
    }),
    // The reminders of the person's watches for the items of this add-on, so
    // its page can mark them. The add-on reads only its own items: the host
    // asks for this add-on's ID, never one the add-on names.
    reminders: Object.freeze({
      async list() {
        alive()
        if (typeof host.reminders !== 'function') return []
        const rows = await host.reminders(addonId)
        return (Array.isArray(rows) ? rows : []).map((r) => Object.freeze({
          id: String(r.id || ''), itemId: String(r.item_id || ''), watchId: String(r.watch_id || ''),
          due: typeof r.due === 'string' ? r.due : null, itemTime: typeof r.item_time === 'string' ? r.item_time : null,
          skipped: r.skipped === true,
        }))
      },
      async skip(watchId, id) {
        alive()
        if (typeof host.skipReminder !== 'function') throw new AddonSdkError('unavailable', 'This host has no reminders')
        // The host names the add-on, so the server refuses a reminder of a
        // watch on another add-on's items.
        return host.skipReminder(addonId, String(watchId), String(id))
      },
      // What the signed-in person chose for one resource of this add-on
      // (manifest events with recipients). The host sends these reminders
      // itself; where they arrive is chosen in the person's setup of the
      // add-on.
      settings: (resourceId, options) => reminderCall({ op: 'get', resourceId }, options),
      // The language of the reminders is the one the person reads the app in.
      saveSettings: (resourceId, setting, options) => reminderCall({ op: 'save', resourceId, setting, language: String(host.language?.() || 'en') }, options),
      dismiss: (resourceId, options) => reminderCall({ op: 'dismiss', resourceId }, options),
      test: (resourceId, options) => reminderCall({ op: 'test', resourceId }, options),
    }),
    navigation: Object.freeze({
      navigate(subpath, options) {
        alive()
        const r = resolveSubpath(subpath, pages)
        if (!r) throw new AddonSdkError('invalid_path', 'An add-on may navigate only to its own declared pages')
        bindings.navigate?.(`${addonPrefix(addonId)}/${r.path}${r.search ? `?${r.search}` : ''}`, { replace: options?.replace === true })
        return true
      },
      href(subpath) {
        const r = resolveSubpath(subpath, pages)
        if (!r) throw new AddonSdkError('invalid_path', 'An add-on may link only to its own declared pages')
        return `${addonPrefix(addonId)}/${r.path}${r.search ? `?${r.search}` : ''}`
      },
      // Opens a page of the app itself (a core page or a page of another
      // add-on), for a link that leaves this add-on. Only /app/... addresses
      // pass: no other origin, scheme or API route.
      openApp(address, options) {
        alive()
        const target = appAddress(address)
        if (!target) throw new AddonSdkError('invalid_path', 'An add-on may open only addresses under /app')
        // The only state a page may hand over is the way back: where it was and
        // what to call it, as short strings (the Model Editor reads these).
        const from = options?.state?.from
        const fromLabel = options?.state?.fromLabel
        const state = typeof from === 'string' && from.startsWith('/app') && from.length <= 2048 && typeof fromLabel === 'string' && fromLabel.length <= 80
          ? { from, fromLabel }
          : undefined
        // The bare address of an add-on has always meant "go to that add-on".
        // The host's page of it is at that address now, so say which is meant.
        const entry = isAddonEntry(target)
        const carried = entry ? { ...state, addonEntry: true } : state
        bindings.navigate?.(target, { replace: options?.replace === true, ...(carried ? { state: carried } : {}) })
        return true
      },
      current: () => {
        const c = bindings.current?.() || {}
        return { page: String(c.page || ''), path: String(c.path || ''), search: String(c.search || '') }
      },
    }),
    // Typed calls through the host gateway, bound to this add-on and its
    // generation. There is no raw request and no other add-on's address.
    api: Object.freeze({
      read: (request, options) => callApi('dispatch', { ...request, action: 'read' }, options),
      // A write is only ever stored as a proposal; the host confirms it.
      propose: (request, options) => callApi('propose', request || {}, options),
    }),
    // Draws children into a node outside the add-on's own tree (a full-screen
    // sheet). It is the host's portal; the node must be in the page.
    portal: (children, node) => (host.createPortal && node ? host.createPortal(children, node) : children),
    resources,
    userSettings,
    // Reads that answer with private files. The result is the host's own
    // description of each file (identifier, name, media type, size): the
    // add-on's handle, a path or a URL never reaches the add-on's page. The
    // file is drawn by sdk.ui.ArtifactViewer or ArtifactCard from the identifier.
    files: Object.freeze({
      async read(request, options) {
        const result = await callApi('dispatchFile', { ...request, action: 'read' }, options)
        alive()
        for (const file of result?.files || []) {
          if (/^a[0-9a-f]{32}$/.test(file.id)) issuedFiles.add(file.id)
        }
        while (issuedFiles.size > 1024) issuedFiles.delete(issuedFiles.values().next().value)
        return result
      },
      // Only handles issued to this live SDK can be previewed. The host still
      // revalidates the authenticated caller and source resource on download.
      async blob(id, options) {
        alive()
        if (!issuedFiles.has(id)) throw new TypeError('Read this artifact through files.read before previewing it')
        const blob = await host.api.artifactBlob(id, anySignal(signal, options?.signal))
        alive()
        return blob
      },
    }),
    // Asks the host to show the stored proposal of this add-on in the host's
    // approval frame. The frame, Confirm and Cancel stay the host's: the
    // add-on only names the proposal and may supply the card of its details.
    approvals: Object.freeze({
      present(proposalId) {
        alive()
        if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$/.test(String(proposalId))) throw new TypeError('A proposal identifier is required')
        bindings.presentApproval?.(String(proposalId))
      },
    }),
    notify: Object.freeze({
      info: notify('info'),
      success: notify('success'),
      warning: notify('warning'),
      error: notify('error'),
    }),
    // Unsaved edits: the shell asks before it replaces or leaves this page.
    markDirty(flag = true) {
      if (disposed || signal.aborted) return
      const next = flag !== false
      if (next === dirty) return
      dirty = next
      bindings.setDirty?.(next)
    },
    isDirty: () => dirty,
    layers: Object.freeze({ openDialog: layer('dialog'), openPanel: layer('panel') }),
    // The setup of this add-on with the person: its connections, its agents
    // and their roles. The add-on may only ask the host to show it, and hear
    // that it changed; the person ticks and applies everything in the host's
    // own page, and the add-on reads the result with delegation.get.
    delegation: Object.freeze({
      openSetup(options = {}) {
        alive()
        const role = options?.role
        if (!validSetupRole(role)) throw new TypeError('A role is the id of one of the add-on\'s agentRoles')
        const now = Date.now()
        if (now - lastSetupAsk < SETUP_ASK_GAP_MS) return Promise.resolve({ opened: false, via: 'none', reason: 'too_soon' })
        lastSetupAsk = now
        const spec = { role: role || '' }
        // A host with the setup panel shows it over the page; any other
        // host opens the add-on's details, where the person sets it up.
        if (typeof bindings.openSetup === 'function' && bindings.openSetup(spec)) return Promise.resolve({ opened: true, via: 'panel' })
        if (typeof bindings.navigate !== 'function') return Promise.resolve({ opened: false, via: 'none', reason: 'unavailable' })
        bindings.navigate(addonSetupAddress(addonId, spec.role), { replace: false })
        return Promise.resolve({ opened: true, via: 'page' })
      },
      // Opens the host's place picker: "where should this reach you?". The
      // host draws it and saves what the person confirms; the add-on only
      // opens it and reads the answer. It resolves to a list of
      // {connectionId, destinationId, name} for connector.notify, or to null
      // when the person cancels, which changes nothing. A host without it has
      // no pickPlace: test for the function and keep the add-on's own UI.
      pickPlace(options = {}) {
        alive()
        const spec = pickOptions(options)
        if (typeof bindings.pickPlace !== 'function') return Promise.reject(new Error('This page cannot choose places'))
        return Promise.resolve(bindings.pickPlace(spec))
      },
      onSetupChanged: subscribeGuard((fn) => (bindings.subscribeSetup ? bindings.subscribeSetup(() => fn()) : subscribeSetup(addonId, () => fn()))),
    }),
    onDispose(fn) {
      if (typeof fn !== 'function') throw new TypeError('A disposer must be a function')
      if (disposed) { try { fn() } catch { /* ignore */ } return }
      disposers.push(fn)
    },
  }
  return Object.freeze(sdk)
}
