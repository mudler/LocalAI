// Pure rules of the host's file viewer: which view a file gets, and the
// document an HTML file is shown as. The file is untrusted. Nothing here, and
// nothing an add-on passes, can widen what these rules allow.
import { withHead } from '../utils/chatApps.js'

// The largest part of a text file that is drawn, and the largest video that is
// loaded without a press of Play.
export const MAX_TEXT = 1 << 20
export const AUTO_VIDEO = 8 << 20
// A PDF is held whole in memory, so a larger one is a download card. The page
// bound keeps a file of very many empty pages from filling the document.
export const MAX_PDF = 32 << 20
export const MAX_PDF_PAGES = 500

// SVG is absent on purpose: a blob URL of an SVG is a document of this origin
// that runs its scripts.
const VIEWS = new Map([
  ...[['png', 'image/png'], ['jpg', 'image/jpeg'], ['jpeg', 'image/jpeg'], ['gif', 'image/gif'], ['webp', 'image/webp']]
    .map(([ext, type]) => [ext, { kind: 'image', type }]),
  ['mp4', { kind: 'video', type: 'video/mp4' }],
  ['webm', { kind: 'video', type: 'video/webm' }],
  ['pdf', { kind: 'pdf', type: 'application/pdf' }],
  ...['html', 'htm'].map(ext => [ext, { kind: 'page', type: 'text/html' }]),
  ...['txt', 'log', 'md', 'json', 'csv', 'yaml', 'yml', 'diff', 'patch', 'xml'].map(ext => [ext, { kind: 'text', type: 'text/plain' }]),
])

// What a browser opens as a page from a saved file. Such a file is never given
// to the person. Unlike the view, the media type of the add-on counts here,
// because it can only take a download away.
const PAGE_NAMES = /\.(html?|xhtml|xht|shtml|mht|mhtml)$/i
const PAGE_TYPES = new Set(['text/html', 'application/xhtml+xml', 'text/x-server-parsed-html', 'multipart/related', 'application/x-mimearchive'])
const savedName = (name) => (typeof name === 'string' ? name.replace(/[. ]+$/, '') : '')

export function opensAsPage(name, mediaType) {
  const type = typeof mediaType === 'string' ? mediaType.split(';')[0].trim().toLowerCase() : ''
  return PAGE_NAMES.test(savedName(name)) || PAGE_TYPES.has(type)
}

// The extension of the host record's name picks the view. The media type of
// the record is not used: it comes from the add-on. Dots and spaces at the end
// are not part of the name: a browser drops them when it saves the file.
export function viewKind(name) {
  const ext = /\.([^.]+)$/.exec(savedName(name))
  const view = ext && VIEWS.get(ext[1].toLowerCase())
  return view ? { ...view } : { kind: 'none', type: 'application/octet-stream' }
}

// The policy of an HTML file. Its scripts run, in an opaque origin, and
// nothing it names is fetched.
export const MOCK_CSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; media-src data:; font-src data:; connect-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'"

// What the frame says to the page around it when its document is left. The
// frame's load events alone miss a mock that leaves while it loads: the first
// one then belongs to the other page. The message arrives with no source, so
// it carries a token of its frame. (beforeunload does not fire in this case.)
export const leftMessage = (token) => `localai-mock-left ${token}`

const leaving = (token) => `(function () {
  var send = parent.postMessage.bind(parent)
  addEventListener('pagehide', function () { send('${leftMessage(token)}', '*') })
})()`

// In a srcdoc frame "#x" resolves against the address of the page around it,
// so following such a link would load that page into the frame. This script
// moves inside the document instead, unless the mock handled the click: it
// listens last (added during the capture phase), and when the mock stops the
// event on its way it decides at that moment.
const ANCHORS = `(function () {
  addEventListener('click', function (event) {
    var link = event.composedPath().find(function (n) { return n.localName === 'a' || n.localName === 'area' })
    var href = link && (link.getAttribute('href') || link.getAttribute('xlink:href'))
    if (!href || href.charAt(0) !== '#') return
    var cancelled = false
    var done = false
    function go() {
      if (done) return
      done = true
      if (event.defaultPrevented) return
      Event.prototype.preventDefault.call(event)
      setTimeout(function () { if (!cancelled) location.hash = href })
    }
    event.preventDefault = function () { cancelled = true; Event.prototype.preventDefault.call(event) }
    ;['stopPropagation', 'stopImmediatePropagation'].forEach(function (name) {
      event[name] = function () { Event.prototype[name].call(event); go() }
    })
    addEventListener('click', function last(e) { removeEventListener('click', last); if (e === event) go() })
  }, true)
})()`

const head = (token) => '<meta http-equiv="x-dns-prefetch-control" content="off">'
  + `<meta http-equiv="Content-Security-Policy" content="${MOCK_CSP}">`
  + `<script>${leaving(token)};${ANCHORS}</script>`

// Elements that load or navigate without a script, which the policy does not
// all stop. noscript goes too: this parser reads its content as markup and the
// frame, where scripts run, reads it as text.
const DROP = 'link, meta, base, iframe, frame, frameset, object, embed, noscript'

// Removes what leaves the document and says how much it removed. A template is
// searched too: the frame turns a declarative shadow root into live content.
function clean(root) {
  let removed = 0
  for (const el of root.querySelectorAll('*')) {
    // An SVG animation can put an address on a link after this ran.
    if (el.matches(DROP) || /href\s*$/i.test(el.getAttribute('attributeName') || '')) {
      el.remove()
      removed++
      continue
    }
    for (const attr of [...el.attributes]) {
      const name = attr.name.toLowerCase()
      const address = name === 'href' || name === 'xlink:href' || attr.localName === 'href'
      if ((address && !attr.value.startsWith('#')) || name === 'action' || name === 'formaction' || name === 'ping') {
        el.removeAttributeNode(attr)
        removed++
      }
    }
    if (el.localName === 'template' && el.content) removed += clean(el.content)
  }
  return removed
}

// The srcdoc of an HTML file, or null when it cannot be made safe. The text of
// a tree does not always parse back to the same tree, so a pass that removed
// nothing proves nothing about its text. The text is read again, behind the
// doctype the frame gets, and is used only when that reading holds nothing to
// remove; otherwise it goes round again.
// `token` is a string of hex digits of the host's own.
export function mockDocument(html, token, Parser = globalThis.DOMParser) {
  const parse = (text) => new Parser().parseFromString(text, 'text/html')
  let text = String(html)
  for (let pass = 0; pass < 4; pass++) {
    const doc = parse(text)
    clean(doc)
    const out = doc.documentElement.outerHTML
    text = withHead(out, '')
    if (!clean(parse(text))) return withHead(out, head(token))
  }
  return null
}
