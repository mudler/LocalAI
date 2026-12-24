import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import { viewKind, opensAsPage, MOCK_CSP, MAX_PDF, MAX_TEXT, mockDocument } from '../../src/addons/artifactViewerModel.js'
import { artifactFacts } from '../../src/addons/artifactFacts.js'

test('artifactviewer: the extension picks the view and the type', () => {
  assert.deepEqual(viewKind('a.PNG'), { kind: 'image', type: 'image/png' })
  assert.deepEqual(viewKind('a.jpeg'), { kind: 'image', type: 'image/jpeg' })
  assert.deepEqual(viewKind('a.jpg'), { kind: 'image', type: 'image/jpeg' })
  assert.deepEqual(viewKind('a.gif'), { kind: 'image', type: 'image/gif' })
  assert.deepEqual(viewKind('a.webp'), { kind: 'image', type: 'image/webp' })
  assert.deepEqual(viewKind('a.mp4'), { kind: 'video', type: 'video/mp4' })
  assert.deepEqual(viewKind('a.webm'), { kind: 'video', type: 'video/webm' })
  assert.deepEqual(viewKind('a.PDF'), { kind: 'pdf', type: 'application/pdf' })
  assert.equal(viewKind('a.htm').kind, 'page')
  assert.equal(viewKind('a.HTML').kind, 'page')
  for (const ext of ['txt', 'log', 'md', 'json', 'csv', 'yaml', 'yml', 'diff', 'patch', 'xml']) {
    assert.equal(viewKind(`a.${ext}`).kind, 'text', ext)
  }
})

test('artifactviewer: everything else is a download card', () => {
  for (const name of ['a.svg', 'a', 'a.html.png.exe', 'a.xhtml', 'png', 'a.constructor', 'a.__proto__', '', undefined, null]) {
    assert.deepEqual(viewKind(name), { kind: 'none', type: 'application/octet-stream' }, String(name))
  }
})

test('artifactviewer: dots and spaces after a name do not hide a page', () => {
  // A browser drops them when it saves, so the saved file is the page.
  for (const name of ['a.html.', 'a.htm ', 'a.HTML . .']) assert.equal(viewKind(name).kind, 'page', JSON.stringify(name))
})

test('artifactviewer: no page is downloadable, whatever the length of its name', () => {
  const NOW = Date.parse('2026-10-14T12:00:00Z')
  const record = (name) => ({ id: 'a' + '1'.repeat(32), name, state: 'complete' })
  for (const name of ['a.html', 'a.HTM', 'a.html.', `${'x'.repeat(250)}.html`]) {
    const facts = artifactFacts(record(name), NOW)
    assert.equal(facts.view.kind, 'page', name)
    assert.equal(facts.downloadable, false, name)
  }
  for (const name of ['a.csv', 'a.zip', 'a.svg', 'a.png']) assert.equal(artifactFacts(record(name), NOW).downloadable, true, name)
})

test('artifactviewer: what opens as a page when saved, by name or by media type', () => {
  for (const ext of ['html', 'htm', 'xhtml', 'XHT', 'shtml', 'mht', 'mhtml', 'xhtml. ']) assert.equal(opensAsPage(`a.${ext}`), true, ext)
  for (const type of ['text/html', 'Text/HTML; charset=utf-8', 'application/xhtml+xml', 'text/x-server-parsed-html', 'multipart/related', 'application/x-mimearchive']) {
    assert.equal(opensAsPage('a.bin', type), true, type)
  }
  for (const [name, type] of [['a.svg', 'image/svg+xml'], ['a.csv', 'text/csv'], ['a.eml', 'message/rfc822'], ['a.xml', 'application/xml'], ['a', undefined]]) {
    assert.equal(opensAsPage(name, type), false, name)
  }
  const NOW = Date.parse('2026-10-14T12:00:00Z')
  for (const record of [{ name: 'a.xhtml' }, { name: 'a.mhtml' }, { name: 'a.bin', mediaType: 'text/html' }]) {
    const facts = artifactFacts({ id: 'a' + '1'.repeat(32), state: 'complete', ...record }, NOW)
    assert.equal(facts.page, true, record.name)
    assert.equal(facts.downloadable, false, record.name)
  }
})

test('artifactviewer: the policy of a mock reaches no network', () => {
  for (const part of ["default-src 'none'", "script-src 'unsafe-inline'", "connect-src 'none'"]) assert.ok(MOCK_CSP.includes(part), part)
  for (const bad of ['http', '*', "'self'", "'unsafe-eval'", 'blob:']) assert.ok(!MOCK_CSP.includes(bad), bad)
  assert.equal(MAX_TEXT, 1 << 20)
})

const { DOMParser } = new JSDOM('').window
const built = (html) => mockDocument(html, 'ab12', DOMParser)
const parsed = (html) => new DOMParser().parseFromString(built(html), 'text/html')

test('artifactviewer: the host head comes before everything the mock wrote', () => {
  const out = built('<!DOCTYPE html><!-- <head> --><html lang="it"><body class="x"><p>hi</p></body></html>')
  assert.ok(out.startsWith('<!doctype html><meta http-equiv="x-dns-prefetch-control" content="off"><meta http-equiv="Content-Security-Policy" content="' + MOCK_CSP + '"><script>'))
  const doc = parsed('<html lang="it"><body class="x"><p>hi</p></body></html>')
  assert.equal(doc.documentElement.lang, 'it')
  assert.equal(doc.body.className, 'x')
})

test('artifactviewer: elements and addresses that leave the mock are removed, scripts stay', () => {
  const doc = parsed(`<link rel="dns-prefetch" href="//x.test"><meta http-equiv="refresh" content="0;url=//x.test"><base href="//x.test/">
    <iframe srcdoc="x"></iframe><object data="x"></object><embed src="x"><noscript><p>n</p></noscript>
    <a id="out" href="/api/models" ping="//x.test">o</a><a id="in" href="#there">i</a>
    <svg><a id="svg" xlink:href="//x.test"><text>t</text></a><a id="svgin" xlink:href="#there"><set attributeName="href" to="//x.test"></set><animate attributeName="xlink:href" values="//x.test"></animate></a></svg>
    <form action="//x.test"><button formaction="//x.test">b</button></form>
    <button id="js" onclick="go()">g</button><script>function go() {}</script>`)
  assert.equal(doc.querySelectorAll('link, base, iframe, frame, frameset, object, embed, noscript, set, animate').length, 0)
  assert.equal(doc.querySelectorAll('meta').length, 2)
  assert.equal(doc.querySelector('#out').getAttribute('href'), null)
  assert.equal(doc.querySelector('#out').getAttribute('ping'), null)
  assert.equal(doc.querySelector('#in').getAttribute('href'), '#there')
  assert.equal(doc.querySelector('#svg').getAttributeNS('http://www.w3.org/1999/xlink', 'href'), null)
  assert.equal(doc.querySelector('#svgin').getAttributeNS('http://www.w3.org/1999/xlink', 'href'), '#there')
  assert.equal(doc.querySelectorAll('[action], [formaction]').length, 0)
  assert.equal(doc.querySelector('#js').getAttribute('onclick'), 'go()')
  assert.equal(doc.querySelectorAll('script').length, 2)
})

test('artifactviewer: the content of templates, also declarative shadow roots, is cleaned too', () => {
  const doc = parsed('<div><template shadowrootmode="open"><a href="//x.test">a</a><iframe></iframe><template><link href="//x.test"><a href="//x.test">b</a></template></template></div>')
  const outer = doc.querySelector('template').content
  assert.equal(outer.querySelector('iframe'), null)
  assert.equal(outer.querySelector('a').getAttribute('href'), null)
  const inner = outer.querySelector('template').content
  assert.equal(inner.querySelector('link'), null)
  assert.equal(inner.querySelector('a').getAttribute('href'), null)
})

// Markup whose serialization parses into another tree: the first pass finds
// nothing, and reading its text back makes a live meta refresh.
const MUTATING = '<form><math><mtext></form><form><mglyph><style></math><meta http-equiv="refresh" content="9;url=https://x.invalid/">'

test('artifactviewer: markup that changes when it is read again keeps no refresh', () => {
  for (const html of [MUTATING, `<!doctype html>${MUTATING}`]) {
    const doc = parsed(html)
    assert.deepEqual([...doc.querySelectorAll('meta')].map(m => m.getAttribute('http-equiv')), ['x-dns-prefetch-control', 'Content-Security-Policy'])
  }
})

test('artifactviewer: a document that never settles is refused', () => {
  class Unsettled {
    parseFromString() { return new DOMParser().parseFromString('<link>', 'text/html') }
  }
  assert.equal(mockDocument('x', 'ab12', Unsettled), null)
})

test('artifactviewer: a PDF over the bound is a download card', () => {
  const facts = (size, name = 'a.pdf') => artifactFacts({ id: 'a' + '1'.repeat(32), name, size, state: 'complete' })
  assert.equal(facts(MAX_PDF).view.kind, 'pdf')
  assert.equal(facts(MAX_PDF + 1).view.kind, 'none')
  assert.equal(facts(MAX_PDF + 1).downloadable, true)
  // A record with no size is bounded while it is read.
  assert.equal(facts(undefined).view.kind, 'pdf')
  assert.equal(facts(MAX_PDF + 1, 'a.txt').view.kind, 'text')
})
