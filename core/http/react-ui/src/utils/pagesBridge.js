// The pages of the workspace: the frame a page runs in and the host side of its
// bridge. A page is HTML from the user's files, so it is untrusted: it runs in
// <iframe sandbox="allow-scripts"> with an opaque origin, under a policy that
// reaches no network, and talks to LocalAI only through a MessageChannel that
// the host hands over when the frame loads. No network and no DOM here.

import { withHead } from './chatApps.js'
import { scriptJSON } from './pageAssets.js'
import { LINK_ERRORS, pageLinkTarget } from './pageLinks.js'

export const MAX_TEXT = 4000
export const MAX_PATH = 256
// A file is at most 1 MiB; a string of that many UTF-16 units is at least as
// many bytes, and the server checks the bytes.
export const MAX_CONTENT = 1 << 20
const MAX_IN_FLIGHT = 8
// Link opens of one page: a burst, then one every few seconds, so a page
// cannot bury the person in questions.
const LINK_BURST = 5
const LINK_EVERY_MS = 3000
// Messages a page asks to send (chat.send), as the server limits them after
// Send (see the Limits of docs/content/features/pages.md): each one is a question to the
// person, so a burst is small and the rest wait.
const SEND_BURST = 3
const SEND_EVERY_MS = 20000
// Errors of a page's script that the host records (page.error): the text is cut
// here and again on the server, and a burst is bounded, so a throw inside a 60
// fps loop cannot flood the server.
export const MAX_ERROR_MESSAGE = 500
export const MAX_ERROR_STACK = 1500
const ERROR_BURST = 10
const ERROR_EVERY_MS = 1000

// The browser's own errors say nothing of the page's code.
export function isNoiseError(message) {
  return /^ResizeObserver loop/.test(message) || message === 'Script error.' || message === 'Script error'
}

// The policy of every page: inline script and style, images and fonts as data:
// URLs, and nothing that reaches out. A page with ES modules of its folder
// also gets blob: for scripts (see pageCsp): the host puts each module in as a
// blob: URL that the frame makes itself, which reaches no network.
export const PAGE_CSP = pageCsp(false)

export function pageCsp(modules) {
  return [
  "default-src 'none'",
  modules ? "script-src 'unsafe-inline' blob:" : "script-src 'unsafe-inline'",
  "style-src 'unsafe-inline'",
  'img-src data:',
  'font-src data:',
  "connect-src 'none'",
  "frame-src 'none'",
  "form-action 'none'",
  "base-uri 'none'",
  "object-src 'none'",
  ].join('; ')
}

// The bridge inside the frame. INFO is replaced with the page's name, title,
// theme, mode ('page', 'widget' in a tile, or 'area' in the page area of Home)
// and tile size (empty in the area, which is always the full width), the notes of the
// files that did not go in (written to the console) and the banner that says
// so in the page. It is plain ES5 (with Reflect.apply) and must never contain
// a closing script tag.
//
// A tile changes size without a reload: the host sends {event: 'mode', data:
// {mode, size}}, the bridge updates localai.page and the data-mode and
// data-size attributes of <html>, then calls the page's 'mode' listeners.
//
// A frame with a budget (utils/frameWatch.js: a tile, the page area and the
// dock; INFO.beat is true) gets about once a second from the bridge a
// {beat: 1, busy} over the port, busy being the time in ms that
// the page kept the thread busy since the last beat (long tasks, and how late
// the beat's own timer fired). A page that stops the beats is stopped.
//
// It also gives fetch() and XMLHttpRequest the files of the page's folder: a
// relative URL (data.json, ./data/x.json?v=2) is read with files.read and
// answered with a Response (200, or 404 for a missing file); any other URL is
// refused with a TypeError, because the frame has no network. The resolution
// of a URL is the one of resolvePagePath in pageAssets.js; the unit tests
// check that both agree.
//
// The budget must hold against the page: this script runs before any of the
// page's, so it keeps here the functions the beats and the port depend on
// (the clock, the timer, the long task observer, the getters of a message
// event, the setter and post of a port). A page that replaces them later
// changes only its own copy. The observer starts here, before the page, and
// the init message is taken in the capture phase and stopped, so no script
// of the page sees the port.
const BOOTSTRAP = `(function () {
  'use strict'
  var info = INFO
  var apply = Reflect.apply
  function own(C, key) {
    try {
      var d = C && C.prototype && Object.getOwnPropertyDescriptor(C.prototype, key)
      return d || null
    } catch (err) { return null }
  }
  function getter(C, key) { var d = own(C, key); return d && d.get ? d.get : null }
  function read(get, obj, key) { return get ? apply(get, obj, []) : obj[key] }
  var clock = Date.now, every = typeof setInterval === 'function' ? setInterval : null, parentWin = window.parent
  var evData = getter(typeof MessageEvent === 'function' && MessageEvent, 'data')
  var evPorts = getter(typeof MessageEvent === 'function' && MessageEvent, 'ports')
  var evSource = getter(typeof MessageEvent === 'function' && MessageEvent, 'source')
  var stopEvent = (own(typeof Event === 'function' && Event, 'stopImmediatePropagation') || {}).value || null
  var portPost = (own(typeof MessagePort === 'function' && MessagePort, 'postMessage') || {}).value || null
  var portOnMessage = (own(typeof MessagePort === 'function' && MessagePort, 'onmessage') || {}).set || null
  var listEntries = (own(typeof PerformanceObserverEntryList === 'function' && PerformanceObserverEntryList, 'getEntries') || {}).value || null
  var entryDuration = getter(typeof PerformanceEntry === 'function' && PerformanceEntry, 'duration')
  function post(m) {
    if (portPost) apply(portPost, port, [m])
    else port.postMessage(m)
  }
  // The long tasks of the page, from before its first line.
  var busy = 0
  try {
    if (typeof PerformanceObserver === 'function') {
      new PerformanceObserver(function (list) {
        var es = listEntries ? apply(listEntries, list, []) : list.getEntries()
        for (var k = 0; k < es.length; k++) busy += read(entryDuration, es[k], 'duration')
      }).observe({ entryTypes: ['longtask'] })
    }
  } catch (err) { /* no long tasks here: the late timer still counts */ }
  var MODES = { page: 1, widget: 1, area: 1 }, SIZES = { compact: 1, small: 1, medium: 1, large: 1 }
  var root = document.documentElement
  function setMode() {
    root.setAttribute('data-mode', info.mode)
    if (info.size) root.setAttribute('data-size', info.size)
    else if (root.removeAttribute) root.removeAttribute('data-size')
  }
  root.setAttribute('data-theme', info.theme)
  setMode()
  root.style.colorScheme = info.theme
  var port = null, queue = [], seq = 0, waiting = {}, listeners = { 'files.changed': [], 'visibility': [], 'mode': [], 'theme': [] }
  function deliver(ev) {
    var m = read(evData, ev, 'data')
    if (!m || typeof m !== 'object') return
    if (typeof m.id === 'number' && waiting[m.id] && 'chunk' in m) {
      var onChunk = waiting[m.id][2]
      if (onChunk) {
        try { onChunk(m.chunk) } catch (err) { setTimeout(function () { throw err }) }
      }
      return
    }
    if (typeof m.id === 'number' && waiting[m.id]) {
      var w = waiting[m.id]
      delete waiting[m.id]
      if (m.error) {
        var err = new Error(String(m.error.message || 'the call failed'))
        err.code = m.error.code
        if (typeof m.error.status === 'number') err.status = m.error.status
        w[1](err)
      } else w[0](m.result)
      return
    }
    if (m.event === 'mode') {
      var d = m.data || {}
      if (!MODES[d.mode] || (d.mode === 'widget' ? !SIZES[d.size] : d.size)) return
      if (d.mode === info.mode && (d.size || '') === info.size) return
      info.mode = d.mode
      info.size = d.size || ''
      setMode()
      m = { event: 'mode', data: { mode: info.mode, size: info.size } }
    }
    if (m.event === 'theme') {
      var th = m.data && m.data.theme
      if (th !== 'dark' && th !== 'light') return
      if (th === info.theme) return
      info.theme = th
      root.setAttribute('data-theme', th)
      root.style.colorScheme = th
      m = { event: 'theme', data: { theme: th } }
    }
    if (typeof m.event === 'string' && listeners[m.event]) {
      listeners[m.event].slice().forEach(function (fn) {
        try { fn(m.data) } catch (err) { setTimeout(function () { throw err }) }
      })
    }
  }
  // Only the parent's init: the page's own messages go on to its listeners.
  window.addEventListener('message', function (e) {
    var d = read(evData, e, 'data')
    if (read(evSource, e, 'source') !== parentWin || !d || d.type !== 'localai:init') return
    if (stopEvent) apply(stopEvent, e, [])
    else if (e.stopImmediatePropagation) e.stopImmediatePropagation()
    var ports = read(evPorts, e, 'ports')
    if (port || !ports || ports.length !== 1) return
    port = ports[0]
    if (portOnMessage) apply(portOnMessage, port, [deliver])
    else port.onmessage = deliver
    for (var i = 0; i < queue.length; i++) post(queue[i])
    queue = []
    if (info.beat) beat()
  }, true)
  // The beats of the budget, for a frame with a budget: the time since the last one
  // beyond the timer's own period is time the page held the thread, and so
  // is each long task. The load of the page is not counted: a page that never
  // loads gets no port and the host stops it for no first beat.
  var lastBeat = 0
  function beat() {
    if (lastBeat || !every) return
    lastBeat = clock()
    busy = 0
    every(function () {
      var t = clock(), late = t - lastBeat - 1000
      lastBeat = t
      var b = late > 50 && late > busy ? late : busy
      busy = 0
      try { post({ beat: 1, busy: (b + 0.5) | 0 }) } catch (err) { /* the host closed the port */ }
    }, 1000)
  }
  function send(m) {
    if (port) post(m)
    else queue.push(m)
  }
  // start sends a call and gives its id with the promise of its answer;
  // onChunk gets the partial results of a call that streams.
  function start(method, params, onChunk) {
    var id = ++seq
    var promise = new Promise(function (resolve, reject) {
      waiting[id] = [resolve, reject, onChunk]
      send({ id: id, method: method, params: params })
    })
    return { id: id, promise: promise }
  }
  function call(method, params) { return start(method, params).promise }

  // The AI of the page (localai.call and the helpers): the host makes the
  // call, this frame holds no credential and reaches no network. A page can
  // use only what page.json declares and the person allowed.
  function aiError(code, message) {
    var e = new Error(message)
    e.code = code
    return e
  }
  function aiStart(kind, id, request, opts, onChunk) {
    var h = start('ai.call', { kind: kind, id: id, request: request, stream: !!(opts && opts.stream) || !!onChunk }, onChunk)
    var signal = opts && opts.signal
    if (signal) {
      var stop = function () {
        var w = waiting[h.id]
        if (!w) return
        delete waiting[h.id]
        send({ abort: h.id })
        w[1](aiError('aborted', 'the call was aborted'))
      }
      if (signal.aborted) stop()
      else signal.addEventListener('abort', stop, { once: true })
    }
    h.promise.then(null, function () {})
    return h
  }
  // With {stream: true} the result is an async iterable of the chunks, and
  // its result property is the promise of the whole answer.
  function aiCall(kind, id, request, opts) {
    if (!(opts && opts.stream)) return aiStart(kind, id, request, opts).promise
    var chunks = [], pull = null, done = false, failure = null
    function wake(fn) {
      if (!pull) return
      var p = pull
      pull = null
      fn(p)
    }
    var h = aiStart(kind, id, request, opts, function (c) {
      if (pull) wake(function (p) { p[0]({ value: c, done: false }) })
      else chunks.push(c)
    })
    h.promise.then(function () {
      done = true
      wake(function (p) { p[0]({ value: undefined, done: true }) })
    }, function (e) {
      done = true
      failure = e
      wake(function (p) { p[1](e) })
    })
    var it = {
      next: function () {
        if (chunks.length) return Promise.resolve({ value: chunks.shift(), done: false })
        if (failure) return Promise.reject(failure)
        if (done) return Promise.resolve({ value: undefined, done: true })
        return new Promise(function (resolve, reject) { pull = [resolve, reject] })
      }
    }
    var out = { result: h.promise }
    if (typeof Symbol === 'function' && Symbol.asyncIterator) out[Symbol.asyncIterator] = function () { return it }
    return out
  }
  var agentListeners = {}
  function agentEmit(id, event, data) {
    var list = (agentListeners[id + '|' + event] || []).slice()
    for (var i = 0; i < list.length; i++) {
      try { list[i](data) } catch (err) { setTimeout(function () { throw err }) }
    }
  }
  // The height of the page's content: the box of <html>, which is as high as
  // what the page draws unless the page makes it fill the frame.
  var rootRect = (own(typeof Element === 'function' && Element, 'getBoundingClientRect') || {}).value || null
  function contentHeight() {
    try {
      var r = rootRect ? apply(rootRect, root, []) : root.getBoundingClientRect ? root.getBoundingClientRect() : null
      return r && r.height > 0 ? Math.ceil(r.height) : 0
    } catch (err) { return 0 }
  }
  var api = {
    page: Object.freeze({
      name: info.name, title: info.title,
      get mode() { return info.mode },
      get size() { return info.size },
      // Asks the host for a height (the page area of Home follows it, within
      // its limits); with no argument, the height of the document.
      resize: function (height) { return call('page.resize', { height: height === undefined ? contentHeight() : height }) }
    }),
    files: Object.freeze({
      read: function (path) { return call('files.read', { path: path }) },
      write: function (path, content, opts) { return call('files.write', { path: path, content: content, base: opts && opts.base }) },
      list: function (dir) { return call('files.list', { dir: dir || '' }) }
    }),
    chat: Object.freeze({
      send: function (text) { return call('chat.send', { text: text }) },
      // The chat completions of a model the page declared: localai.chat.completions({model, messages}, {stream, signal})
      completions: function (request, opts) { return aiCall('model', request && request.model, request, opts) }
    }),
    // localai.call(kind, id, request, {stream, signal}) for any declared kind
    // ('model', 'agent' or 'chat'; id is left out for chat).
    call: function (kind, id, request, opts) { return aiCall(kind, id, request, opts) },
    agents: Object.freeze({
      // Sends a message to a declared agent. The listeners of agents.on hear the
      // text and the tools as they come; the promise resolves to {text, tools}.
      send: function (id, text, opts) {
        var h = aiStart('agent', id, { message: text }, opts, function (c) {
          if (c && c.type === 'text') agentEmit(id, 'text', c.text)
          else if (c && c.type === 'tool') agentEmit(id, 'tool', c.name)
        })
        h.promise.then(function (r) { agentEmit(id, 'done', r) }, function (e) { agentEmit(id, 'error', e) })
        return h.promise
      },
      on: function (id, event, fn) {
        if ((event !== 'text' && event !== 'tool' && event !== 'done' && event !== 'error') || typeof fn !== 'function') throw new TypeError('localai.agents.on: unknown event ' + event)
        var key = id + '|' + event
        ;(agentListeners[key] = agentListeners[key] || []).push(fn)
        return function () {
          var i = (agentListeners[key] || []).indexOf(fn)
          if (i >= 0) agentListeners[key].splice(i, 1)
        }
      }
    }),
    ai: Object.freeze({
      // true when the page declared what is asked for (any grant with no
      // argument) and the person allowed AI for this page. It says nothing of
      // the viewer's access: the host checks that at each call.
      available: function (kind, id) {
        var ai = info.ai || {}
        if (!ai.allowed) return false
        var list = ai.grants || []
        if (kind === undefined) return list.length > 0
        for (var i = 0; i < list.length; i++) {
          if (list[i].kind === kind && (kind === 'chat' || list[i].id === id)) return true
        }
        return false
      }
    }),
    on: function (event, fn) {
      if (!listeners[event] || typeof fn !== 'function') throw new TypeError('localai.on: unknown event ' + event)
      listeners[event].push(fn)
      return function () {
        var i = listeners[event].indexOf(fn)
        if (i >= 0) listeners[event].splice(i, 1)
      }
    }
  }
  Object.defineProperty(window, 'localai', { value: Object.freeze(api), enumerable: true })

  // Errors: what the page's script throws, and the promises it leaves
  // unhandled, go to the host over the port, which records them for the
  // assistant to read (page_errors). Nothing is shown in the page and nothing
  // goes to the chat. The same error is sent once and its repeats are counted
  // and sent every few seconds, and at most 20 different ones leave the frame,
  // so a throw in an animation loop costs one message. Line numbers count the
  // lines that LocalAI put before the page, so they are the page's own.
  var errSeen = {}, errKinds = 0, errRepeats = {}, errTimer = 0
  function errCut(v, n) { return String(v == null ? '' : v).slice(0, n) }
  function flushErrors() {
    errTimer = 0
    var list = errRepeats
    errRepeats = {}
    for (var k in list) call('page.error', list[k]).then(null, function () {})
  }
  function reportError(message, line, col, stack, filename) {
    try {
      message = errCut(message, 500)
      if (!message || /^ResizeObserver loop/.test(message) || message === 'Script error.' || message === 'Script error') return
      // The document of the page: its lines count the ones put before it. A
      // script file of the folder (put in as text with its name) and a module
      // (a blob) count their own lines, so they keep them and name the file.
      var file = ''
      var own = typeof filename !== 'string' || filename === '' || /^(about:|https?:|data:)/i.test(filename)
      if (!own) file = /^blob:/i.test(filename) ? 'a module' : errCut(filename, 100)
      if (typeof line !== 'number' || line < 1) line = 0
      else if (own) line = line > info.shift ? line - info.shift : 0
      col = line && typeof col === 'number' && col > 0 ? col : 0
      var key = [message, file, line, col].join(' | ')
      if (errSeen[key]) {
        var r = errRepeats[key] || (errRepeats[key] = { message: message, stack: '', file: file, line: line, column: col, count: 0 })
        r.count++
        if (!errTimer) errTimer = setTimeout(flushErrors, 5000)
        return
      }
      if (errKinds >= 20) return
      errKinds++
      errSeen[key] = true
      call('page.error', { message: message, stack: errCut(stack, 1500), file: file, line: line, column: col, count: 1 }).then(null, function () {})
    } catch (e) { /* the capture never breaks the page */ }
  }
  window.addEventListener('error', function (e) {
    try {
      if (!e || typeof e.message !== 'string' || !e.message) return
      reportError(e.message, e.lineno, e.colno, e.error && e.error.stack, e.filename)
    } catch (err) { /* a hostile error object */ }
  })
  window.addEventListener('unhandledrejection', function (e) {
    try {
      var r = e && e.reason, m
      if (r && typeof r === 'object' && typeof r.message === 'string') m = (r.name ? r.name + ': ' : '') + r.message
      else m = errCut(r, 500)
      reportError('Unhandled promise rejection: ' + m, 0, 0, r && r.stack)
    } catch (err) { /* a hostile reason */ }
  })

  var NET_OFF = 'network is off in pages; put the data in a file next to the page'
  var TYPES = { json: 'application/json', geojson: 'application/geo+json', txt: 'text/plain', md: 'text/markdown', csv: 'text/csv', tsv: 'text/tab-separated-values',
    html: 'text/html', htm: 'text/html', css: 'text/css', js: 'text/javascript', mjs: 'text/javascript', svg: 'image/svg+xml', xml: 'application/xml', yaml: 'application/yaml', yml: 'application/yaml' }
  var STATUS = { 200: 'OK', 404: 'Not Found', 413: 'Payload Too Large', 415: 'Unsupported Media Type' }
  function typeOf(p) {
    var m = /\\.([a-z0-9]+)$/i.exec(p)
    var t = (m && TYPES[m[1].toLowerCase()]) || 'text/plain'
    return t + '; charset=utf-8'
  }
  // A relative URL to a path of the page's folder: {path} or {error}.
  function pagePath(ref) {
    var s = String(ref).trim()
    if (s === '' || s[0] === '#' || s[0] === '?') return { error: 'fetch needs a file name next to the page' }
    if (/^[a-z][a-z0-9+.-]*:/i.test(s) || /^[\\/\\\\]/.test(s)) return { error: NET_OFF + ' (' + s.slice(0, 80) + ')' }
    s = s.replace(/[?#][\\s\\S]*$/, '')
    var dec
    try { dec = decodeURIComponent(s) } catch (e) { return { error: 'not a valid file name: ' + s.slice(0, 80) } }
    if (/[\\\\:\\u0000-\\u001f\\u007f]/.test(dec) || dec[0] === '/') return { error: 'not a valid file name: ' + s.slice(0, 80) }
    var out = [], segs = dec.split('/')
    for (var i = 0; i < segs.length; i++) {
      if (segs[i] === '') return { error: 'not a valid file name: ' + s.slice(0, 80) }
      if (segs[i] === '.') continue
      if (segs[i] === '..') {
        if (!out.length) return { error: s.slice(0, 80) + ' is outside the page\\'s folder' }
        out.pop()
        continue
      }
      out.push(segs[i])
    }
    if (!out.length || out.length > 8 || out.join('/').length > 256) return { error: 'not a valid file name: ' + s.slice(0, 80) }
    return { path: out.join('/') }
  }
  // new URL('x', document.baseURI) and new Request('x') resolve against the
  // address of LocalAI's own window; under that folder is the page's folder.
  var baseDir = (function () {
    var b = String(document.baseURI || '').replace(/[?#][\\s\\S]*$/, '')
    return /^https?:/.test(b) ? b.slice(0, b.lastIndexOf('/') + 1) : ''
  })()
  function target(input) {
    var s = typeof input === 'string' ? input
      : (typeof Request === 'function' && input instanceof Request) ? input.url : String(input)
    if (baseDir && s.indexOf(baseDir) === 0) s = s.slice(baseDir.length)
    return pagePath(s)
  }
  var active = 0, pending = []
  function pump() {
    while (active < 4 && pending.length) {
      var job = pending.shift()
      active++
      call('files.read', { path: job[0] }).then(function (j) {
        return function (f) { active--; pump(); j[1](f) }
      }(job), function (j) {
        return function (e) { active--; pump(); j[2](e) }
      }(job))
    }
  }
  function readFile(path) {
    return new Promise(function (resolve, reject) { pending.push([path, resolve, reject]); pump() })
  }
  var known = { 404: 'not found: ', 413: 'larger than 1 MiB: ', 415: 'not a text file: ' }
  if (typeof Response === 'function') {
    window.fetch = function (input, init) {
      var method = String((init && init.method) || (input && typeof input === 'object' && input.method) || 'GET').toUpperCase()
      var signal = (init && init.signal) || (input && typeof input === 'object' && input.signal)
      var t = target(input)
      if (t.error) return Promise.reject(new TypeError(t.error))
      if (method !== 'GET' && method !== 'HEAD') return Promise.reject(new TypeError('fetch in a page only reads files (GET); save with localai.files.write'))
      if (signal && signal.aborted) return Promise.reject(new DOMException('The fetch was aborted', 'AbortError'))
      function respond(status, body, type) {
        var r = new Response(method === 'HEAD' ? null : body, { status: status, statusText: STATUS[status], headers: { 'content-type': type } })
        try { Object.defineProperty(r, 'url', { value: t.path }) } catch (e) { /* keep the empty url */ }
        return r
      }
      return readFile(t.path).then(function (f) {
        if (signal && signal.aborted) throw new DOMException('The fetch was aborted', 'AbortError')
        return respond(200, String(f.content), typeOf(t.path))
      }, function (e) {
        if (known[e.status]) return respond(e.status, known[e.status] + t.path, 'text/plain; charset=utf-8')
        throw new TypeError('could not read ' + t.path + ': ' + e.message)
      })
    }
  }

  function PageXHR() {
    this.readyState = 0; this.status = 0; this.statusText = ''; this.responseText = ''; this.response = ''
    this.responseType = ''; this.responseURL = ''; this.timeout = 0; this.withCredentials = false
    this.upload = { addEventListener: function () {}, removeEventListener: function () {} }
    this._l = {}; this._m = 'GET'; this._u = ''; this._ct = ''; this._run = 0
  }
  var X = PageXHR.prototype
  var states = ['UNSENT', 'OPENED', 'HEADERS_RECEIVED', 'LOADING', 'DONE']
  for (var si = 0; si < states.length; si++) { PageXHR[states[si]] = si; X[states[si]] = si }
  X.open = function (method, url, async) {
    if (async === false) throw new DOMException('synchronous XMLHttpRequest does not work in pages; use the async form', 'InvalidAccessError')
    this._m = String(method || 'GET').toUpperCase(); this._u = url; this._run++
    this.status = 0; this.statusText = ''; this.responseText = ''; this.response = ''; this._ct = ''
    this._state(1)
  }
  X.setRequestHeader = function () {}
  X.overrideMimeType = function () {}
  X.getResponseHeader = function (n) { return this.readyState >= 2 && String(n).toLowerCase() === 'content-type' ? this._ct || null : null }
  X.getAllResponseHeaders = function () { return this.readyState >= 2 && this._ct ? 'content-type: ' + this._ct + '\\r\\n' : '' }
  X.addEventListener = function (type, fn) { if (typeof fn === 'function') (this._l[type] = this._l[type] || []).push(fn) }
  X.removeEventListener = function (type, fn) {
    var l = this._l[type] || [], i = l.indexOf(fn)
    if (i >= 0) l.splice(i, 1)
  }
  X._fire = function (type) {
    var self = this, ev = { type: type, target: this, currentTarget: this, lengthComputable: false, loaded: 0, total: 0 }
    var fns = (typeof this['on' + type] === 'function' ? [this['on' + type]] : []).concat(this._l[type] || [])
    fns.forEach(function (fn) {
      try { fn.call(self, ev) } catch (err) { setTimeout(function () { throw err }) }
    })
  }
  X._state = function (n) { this.readyState = n; this._fire('readystatechange') }
  X.abort = function () {
    this._run++
    if (this.readyState > 0 && this.readyState < 4) { this._state(4); this._fire('abort'); this._fire('loadend') }
    this.readyState = 0
  }
  X.send = function () {
    if (this.readyState !== 1) throw new DOMException('send() needs open() first', 'InvalidStateError')
    var x = this, run = this._run, t = target(this._u)
    function fail(msg) {
      if (x._run !== run) return
      console.error('XMLHttpRequest: ' + msg)
      x._state(4); x._fire('error'); x._fire('loadend')
    }
    function done(status, text, type) {
      if (x._run !== run) return
      x.status = status; x.statusText = STATUS[status]; x.responseURL = t.path; x._ct = type
      x._state(2); x._state(3)
      var rt = x.responseType
      if (rt === 'json') { try { x.response = JSON.parse(text) } catch (e) { x.response = null } }
      else if (rt === 'arraybuffer') x.response = new TextEncoder().encode(text).buffer
      else if (rt === 'blob') x.response = new Blob([text], { type: type })
      else { x.responseText = text; x.response = text }
      x._state(4); x._fire('load'); x._fire('loadend')
    }
    this._fire('loadstart')
    if (t.error) return void setTimeout(function () { fail(t.error) })
    if (this._m !== 'GET' && this._m !== 'HEAD') return void setTimeout(function () { fail('a page only reads files (GET); save with localai.files.write') })
    readFile(t.path).then(function (f) { done(200, String(f.content), typeOf(t.path)) }, function (e) {
      if (known[e.status]) done(e.status, known[e.status] + t.path, 'text/plain; charset=utf-8')
      else fail('could not read ' + t.path + ': ' + e.message)
    })
  }
  window.XMLHttpRequest = PageXHR

  // Links: the sandbox opens no window and cannot leave the frame, so a link
  // to another site is asked to the host, which asks the person. A link to a
  // place in the page (#id) scrolls to it.
  function openLink(href) {
    var s = String(href == null ? '' : href).trim()
    if (s === '' || s[0] === '#') return false
    if (!/^[a-z][a-z0-9+.-]*:/i.test(s) && s.slice(0, 2) !== '//') {
      console.warn('[LocalAI page] the link ' + s.slice(0, 80) + ' opens nothing: a page has no other pages; use an http or https address')
      return true
    }
    call('link.open', { url: s }).then(null, function (e) { console.error('[LocalAI page] the link was not opened: ' + e.message) })
    return true
  }
  function onLinkClick(e) {
    if (e.defaultPrevented || (e.type === 'click' && e.button !== 0) || (e.type === 'auxclick' && e.button !== 1)) return
    var a = e.target && e.target.closest ? e.target.closest('a[href], area[href]') : null
    if (!a) return
    var href = String(a.getAttribute('href')).trim()
    e.preventDefault()
    // A srcdoc resolves #id against LocalAI's address, so the browser would
    // load that address in the frame: scroll to the element here instead.
    if (href[0] === '#') {
      var id = href.slice(1)
      try { id = decodeURIComponent(id) } catch (err) { /* keep it as written */ }
      var el = id ? document.getElementById(id) || document.getElementsByName(id)[0] : null
      if (el) el.scrollIntoView()
      else if (id === '' || id.toLowerCase() === 'top') window.scrollTo(0, 0)
      return
    }
    openLink(href)
  }
  document.addEventListener('click', onLinkClick)
  document.addEventListener('auxclick', onLinkClick)
  window.open = function (url) {
    openLink(url)
    return null
  }

  var notes = info.notes || []
  for (var ni = 0; ni < notes.length; ni++) (notes[ni].level === 'error' ? console.error : console.warn)('[LocalAI page] ' + notes[ni].message)
  if (info.banner) {
    var show = function () {
      var host = document.createElement('localai-notice')
      var root = host.attachShadow({ mode: 'closed' })
      // The colours come from the host theme (the warning roles); the system
      // colours cover a caller that gives none.
      var c = info.colors || {}
      var accent = c.accent || 'Highlight'
      var style = document.createElement('style')
      style.textContent = ':host{all:initial;position:fixed;left:12px;right:12px;bottom:12px;z-index:2147483647;display:flex;justify-content:center;pointer-events:none}' +
        '.n{pointer-events:auto;display:flex;gap:12px;align-items:flex-start;max-width:640px;box-sizing:border-box;padding:10px 12px;border-radius:8px;' +
        'border:1px solid color-mix(in srgb,' + accent + ' 38%,transparent);border-left:4px solid ' + accent + ';' +
        'background:' + (c.bg || 'Canvas') + ';color:' + (c.fg || 'CanvasText') + ';' +
        'font:13px/1.45 system-ui,-apple-system,"Segoe UI",sans-serif;box-shadow:0 6px 24px color-mix(in srgb,CanvasText 18%,transparent)}' +
        'p{margin:0;flex:1;overflow-wrap:anywhere}button{all:unset;cursor:pointer;min-width:24px;min-height:24px;text-align:center;border-radius:4px;font-size:16px;line-height:24px}' +
        'button:focus-visible{outline:2px solid currentColor;outline-offset:1px}button:hover{background:color-mix(in srgb,currentColor 18%,transparent)}'
      var box = document.createElement('div')
      box.className = 'n'
      box.setAttribute('role', 'alert')
      var p = document.createElement('p')
      p.textContent = info.banner
      var close = document.createElement('button')
      close.type = 'button'
      close.textContent = '\\u00d7'
      close.setAttribute('aria-label', info.dismiss || 'Dismiss')
      close.onclick = function () { host.remove() }
      box.appendChild(p); box.appendChild(close)
      root.appendChild(style); root.appendChild(box)
      document.documentElement.appendChild(host)
    }
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', show)
    else show()
  }
})()`

// The document of the frame: the policy, then the bridge, then the loader of
// the page's modules (head, from inlinePageAssets), then the page. All go
// before the page's own markup, so nothing the page wrote runs first or can
// hide the policy.
export const PAGE_MODES = ['page', 'widget', 'area']
export const WIDGET_SIZES = ['small', 'medium', 'large']
// The sizes of a tile: the three of Home, and compact, the strip of a slot.
export const TILE_SIZES = ['compact', ...WIDGET_SIZES]

const newlines = (text) => (text.match(/\n/g) || []).length

// The colours of the notice in the frame, read from the host theme: the
// warning roles, which are plain colour values. A value that is not a plain
// hex colour is dropped, so nothing else can reach the frame's style.
export function noticeColours() {
  if (typeof document === 'undefined') return {}
  const css = getComputedStyle(document.documentElement)
  const read = (name) => {
    const v = css.getPropertyValue(name).trim()
    return /^#[0-9a-fA-F]{3,8}$/.test(v) ? v : undefined
  }
  return { bg: read('--dk-warn-wash'), fg: read('--dk-warn-text'), accent: read('--dk-warn') }
}

// beat: the frame has a budget (PageFrame's budget), so the bridge sends the
// beats whatever the mode: a page in the dock is watched as a tile is.
export function buildPageSrcdoc(html, { name, title, theme, head = '', modules = false, notes = [], banner = '', dismiss = '', mode = 'page', size = '', colors = {}, beat = false, ai = null } = {}) {
  const widget = mode === 'widget'
  const area = mode === 'area'
  const info = scriptJSON({
    // The lines LocalAI puts before the page: the bridge takes them off the
    // line of an error. The JSON has no line break, so they are these of the
    // bridge and the head.
    shift: newlines(BOOTSTRAP) + newlines(head),
    name: String(name || ''), title: String(title || name || ''), theme: theme === 'dark' ? 'dark' : 'light',
    mode: widget ? 'widget' : area ? 'area' : 'page', size: widget ? (TILE_SIZES.includes(size) ? size : 'medium') : '',
    beat: beat === true,
    // What the page may ask for, as localai.ai.available() answers it: the
    // grants it declared and whether the person allowed them. The grants only
    // name the targets; the host checks every call again.
    ai: {
      allowed: Boolean(ai && ai.allowed),
      grants: ((ai && Array.isArray(ai.grants)) ? ai.grants : []).slice(0, 20).map((g) => ({ kind: String(g.kind || ''), id: String(g.id || '').slice(0, 200) })),
    },
    notes: (Array.isArray(notes) ? notes : []).slice(0, 50).map((n) => ({ level: n.level === 'error' ? 'error' : 'warn', message: String(n.message || '').slice(0, 500) })),
    banner: String(banner || '').slice(0, 1000), dismiss: String(dismiss || ''),
    colors: Object.fromEntries(['bg', 'fg', 'accent'].filter((k) => /^#[0-9a-fA-F]{3,8}$/.test(colors && colors[k])).map((k) => [k, colors[k]])),
  })
  const pre = `<meta http-equiv="Content-Security-Policy" content="${pageCsp(modules)}"><script>${BOOTSTRAP.replace('INFO', () => info)}</script>${head}`
  return withHead(html, pre)
}

// The files a page cannot write: code and documents, which the host would run
// or render on the next load. The same judgement as IsCodeFile in
// core/services/studio/pages/codefile.go; both run the table
// core/services/studio/pages/testdata/code-files.json. The server decides; this
// only refuses early.
const CODE_EXT = new Set(['js', 'mjs', 'cjs', 'css', 'html', 'htm', 'svg', 'xml', 'xhtml', 'wasm'])
export const CODE_WRITE_MESSAGE = 'a page can write data files only (such as .json or .txt); ask the assistant to change the code of the page'

export function isCodeFile(path) {
  let s = String(path)
  for (let i = 0; i < 3; i++) {
    let d
    try { d = decodeURIComponent(s) } catch { break }
    if (d === s) break
    s = d
  }
  s = s.normalize('NFKC').toLowerCase().replace(/[\\\u3002\uff61]/g, (c) => (c === '\\' ? '/' : '.'))
  s = s.slice(s.lastIndexOf('/') + 1)
  const colon = s.indexOf(':')
  if (colon >= 0) s = s.slice(0, colon)
  s = s.replace(/[ .\t\r\n\0]+$/, '')
  if (s === 'index' || s === 'page.json') return true
  const dot = s.lastIndexOf('.')
  return dot >= 0 && CODE_EXT.has(s.slice(dot + 1))
}

const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v)
const bad = (what) => ({ code: 'invalid', message: `invalid params: ${what}` })
const okPath = (p, optional) => (optional && (p === undefined || p === '')) || (typeof p === 'string' && p !== '' && p.length <= MAX_PATH)

// createPageHost is the host side of one page's port. Every message from the
// frame goes to receive, which checks its shape and answers through post with
// {id, result} or {id, error}. What a page can reach is the four handlers:
//
//   files.read(path), files.write(path, content, base), files.list(dir)
//   chat.send(text)   resolves to {sent, chat_id}; the host asks the person first.
//                     A burst is limited as for links
//   link.open(url)    resolves to {opened}; only http and https, and the host
//                     asks the person first (links.open gets the checked target)
//   ai.call({kind, id, request, stream})
//                     one call to a model, agent or chat the page declared; ai.call of
//                     the host (utils/pageAi.js) checks it. Answers {chunk} while a
//                     streamed call runs, then {result} or {error: {code, message}}
//   page.resize(h)    the page asks for a height in px; resize(h) (the page area)
//                     clamps it and returns what it applies, and a frame
//                     without resize answers {height: null}
//   page.error(...)   the bridge reports what the page's script threw; errors.report
//                     keeps it for the assistant. Without errors (a shared page)
//                     it records nothing. Bursts are dropped, and a failure is
//                     never shown to the page
//
// The server checks every path again with the user's rights; the checks here
// only refuse a malformed call early.
//
// A message {beat: 1, busy} is the frame's beat (see BOOTSTRAP): it goes to
// onBeat(busy) and gets no answer.
// bucket is a token bucket on the clock now: take() says whether one more
// call fits in a burst of burst, with one token back every everyMs.
function bucket(now, burst, everyMs) {
  let tokens = burst
  let at = now()
  return {
    take() {
      const t = now()
      tokens = Math.min(burst, tokens + Math.floor((t - at) / everyMs))
      if (t - at >= everyMs) at = t
      if (tokens < 1) return false
      tokens--
      return true
    },
  }
}

export function createPageHost({ post, files, chat, links, errors, resize, ai, onBeat, now = Date.now }) {
  let closed = false
  // The calls of ai.call that have not ended, by id, to abort them.
  const aiRuns = new Map()
  let inFlight = 0
  const linkBudget = bucket(now, LINK_BURST, LINK_EVERY_MS)
  const errorBudget = bucket(now, ERROR_BURST, ERROR_EVERY_MS)
  const sendBudget = bucket(now, SEND_BURST, SEND_EVERY_MS)

  const answer = (msg) => { if (!closed) post(msg) }

  async function dispatch(method, p, id) {
    switch (method) {
      case 'files.read':
        if (!okPath(p.path)) throw bad('path')
        return files.read(p.path)
      case 'files.write':
        if (!okPath(p.path)) throw bad('path')
        if (isCodeFile(p.path)) throw { code: 'forbidden', message: CODE_WRITE_MESSAGE }
        if (typeof p.content !== 'string') throw bad('content must be a string')
        if (p.content.length > MAX_CONTENT) throw { code: 'too_large', message: 'the file is larger than 1 MiB' }
        if (p.base !== undefined && p.base !== null && !(Number.isInteger(p.base) && p.base >= 0)) throw bad('base')
        try {
          return await files.write(p.path, p.content, p.base || 0)
        } catch (e) {
          // The server refused the file with 403: answer as the early check does.
          if (e?.status === 403 && e?.body?.error?.type === 'authorization_error') throw { code: 'forbidden', message: String(e?.message || CODE_WRITE_MESSAGE) }
          throw e
        }
      case 'files.list':
        if (!okPath(p.dir, true)) throw bad('dir')
        return files.list(p.dir || '')
      case 'chat.send': {
        const text = typeof p.text === 'string' ? p.text.trim() : ''
        if (text === '' || text.length > MAX_TEXT) throw bad('text is empty or longer than 4000 characters')
        if (!sendBudget.take()) throw { code: 'busy', message: 'too many messages at once; wait a moment' }
        return chat.send(text)
      }
      case 'link.open': {
        const target = pageLinkTarget(p.url)
        if (target.error) throw { code: 'invalid', message: LINK_ERRORS[target.error] }
        if (!links) throw { code: 'unavailable', message: 'links do not open here' }
        if (!linkBudget.take()) throw { code: 'busy', message: 'too many links at once; wait a moment' }
        // The host shows one question: a new link replaces the one before,
        // which answers {opened: false}.
        return { opened: Boolean((await links.open(target))?.opened) }
      }
      case 'ai.call': {
        if (!ai) throw { code: 'unavailable', message: 'AI is not available here' }
        const controller = new AbortController()
        aiRuns.set(id, controller)
        try {
          return await ai.call(
            { kind: p.kind, id: p.id, request: p.request, stream: p.stream === true },
            { signal: controller.signal, onChunk: (chunk) => answer({ id, chunk }) },
          )
        } finally {
          aiRuns.delete(id)
        }
      }
      case 'page.resize': {
        if (typeof p.height !== 'number' || !Number.isFinite(p.height) || p.height < 0) throw bad('height must be a number of pixels')
        return { height: resize ? (resize(p.height) ?? null) : null }
      }
      case 'page.error': {
        // Silent by design: a page that throws gets no error back for it.
        const message = typeof p.message === 'string' ? p.message.trim().slice(0, MAX_ERROR_MESSAGE) : ''
        if (message === '') throw bad('message')
        if (!errors || isNoiseError(message)) return { recorded: false }
        if (!errorBudget.take()) return { recorded: false }
        const int = (v, max) => (Number.isInteger(v) && v > 0 && v <= max ? v : 0)
        try {
          await errors.report({
            message,
            stack: typeof p.stack === 'string' ? p.stack.slice(0, MAX_ERROR_STACK) : '',
            file: typeof p.file === 'string' ? p.file.slice(0, 100) : '',
            line: int(p.line, 1 << 24), column: int(p.column, 1 << 24), count: int(p.count, 1000) || 1,
          })
        } catch {
          return { recorded: false }
        }
        return { recorded: true }
      }
      default:
        throw { code: 'unknown', message: `unknown method: ${method}` }
    }
  }

  return {
    async receive(data) {
      if (closed || !isObject(data)) return
      if (data.beat === 1 && data.id === undefined) {
        onBeat?.(Number.isFinite(data.busy) && data.busy > 0 ? data.busy : 0)
        return
      }
      // {abort: id} stops a call of ai.call; the call then answers aborted.
      if (data.id === undefined && Number.isInteger(data.abort)) {
        aiRuns.get(data.abort)?.abort()
        return
      }
      if (!Number.isInteger(data.id) || data.id < 1) return
      const { id, method } = data
      if (typeof method !== 'string' || method.length > 40) return answer({ id, error: bad('method') })
      if (inFlight >= MAX_IN_FLIGHT) return answer({ id, error: { code: 'busy', message: 'too many calls at once' } })
      inFlight++
      try {
        const result = await dispatch(method, isObject(data.params) ? data.params : {}, id)
        answer({ id, result })
      } catch (e) {
        // The status of a refused read (404, 413, 415) lets fetch() in the
        // frame answer like a server would.
        const error = { code: e?.code || 'failed', message: String(e?.message || 'the call failed').slice(0, 500) }
        if (Number.isInteger(e?.status)) error.status = e.status
        answer({ id, error })
      } finally {
        inFlight--
      }
      return undefined
    },
    // Sends an event to the page: files.changed ({paths}), theme ({theme}:
    // the host theme changed, the frame is not reloaded), visibility
    // ({visible}: the tab or the tile went out of sight, or came back) and
    // mode ({mode, size}: the tile changed size; only known values pass).
    emit(event, payload) {
      if (event === 'files.changed') answer({ event, data: payload })
      else if (event === 'visibility') answer({ event, data: { visible: Boolean(payload?.visible) } })
      else if (event === 'theme') answer({ event, data: { theme: payload?.theme === 'dark' ? 'dark' : 'light' } })
      else if (event === 'mode') {
        const mode = PAGE_MODES.includes(payload?.mode) ? payload.mode : 'page'
        const size = mode === 'widget' ? (TILE_SIZES.includes(payload?.size) ? payload.size : 'medium') : ''
        answer({ event, data: { mode, size } })
      }
    },
    close() {
      closed = true
      for (const c of aiRuns.values()) c.abort()
    },
  }
}
