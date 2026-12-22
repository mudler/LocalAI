import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import createDOMPurify from 'dompurify'
import { Marked } from 'marked'
import { mathExtension, MATH_SANITIZE } from '../../src/utils/markdownMath.js'

// The same pipeline as renderMarkdown in markdown.js, with a purifier bound to
// a fake window.
const purify = createDOMPurify(new JSDOM('').window)
const parser = new Marked({ breaks: true, gfm: true }, mathExtension())
const render = (md) => purify.sanitize(parser.parse(md), MATH_SANITIZE)
const dom = (html) => new JSDOM(`<body>${html}</body>`).window.document

test('markdown math: inline $...$ renders with KaTeX', () => {
  const doc = dom(render('Euler: $e^{i\\pi} + 1 = 0$ holds.'))
  const katex = doc.querySelector('p > .katex')
  assert.ok(katex, doc.body.innerHTML)
  assert.ok(katex.querySelector('math'))
  assert.ok(!doc.querySelector('.katex-display'))
  assert.match(doc.querySelector('p').textContent, /holds\./)
})

test('markdown math: $$...$$ renders as a display block', () => {
  const doc = dom(render('$$\n\\begin{pmatrix} a & b \\\\ c & d \\end{pmatrix}\n$$'))
  const block = doc.querySelector('.katex-display')
  assert.ok(block, doc.body.innerHTML)
  assert.equal(block.querySelector('math').getAttribute('display'), 'block')
  assert.ok(block.querySelector('mtable'))
})

test('markdown math: the TeX source stays in the annotation, not as loose text', () => {
  const doc = dom(render('$x^2$'))
  const annotation = doc.querySelector('math semantics annotation')
  assert.ok(annotation, doc.body.innerHTML)
  assert.equal(annotation.getAttribute('encoding'), 'application/x-tex')
  assert.equal(annotation.textContent, 'x^2')
})

test('markdown math: dollar amounts stay plain text', () => {
  for (const md of ['It costs $5 and $10 today.', 'Price $5, total $10.', 'Between $3-$4 a month']) {
    const html = render(md)
    assert.ok(!/katex/.test(html), `${md} -> ${html}`)
    assert.ok(html.includes('$'), html)
  }
})

test('markdown math: a malformed formula shows its source instead of failing', () => {
  const doc = dom(render('Broken $\\frac{1}{$ here'))
  const err = doc.querySelector('.katex-error')
  assert.ok(err, doc.body.innerHTML)
  assert.match(err.textContent, /\\frac\{1\}\{/)
  assert.match(doc.querySelector('p').textContent, /here/)
})

test('markdown math: math inside code stays literal', () => {
  const doc = dom(render('Use `$x$` or\n\n```\n$$y$$\n```'))
  assert.ok(!doc.querySelector('.katex'), doc.body.innerHTML)
  assert.equal(doc.querySelector('p code').textContent, '$x$')
})

test('markdown math: formulas cannot carry links or handlers', () => {
  const html = render('$\\href{javascript:alert(1)}{x}$ and $\\url{https://evil.example}$')
  const doc = dom(html)
  assert.ok(!doc.querySelector('a'), html)
  for (const el of doc.body.querySelectorAll('*')) {
    for (const a of el.getAttributeNames()) assert.ok(!/^on/i.test(a), `${el.tagName}[${a}]`)
  }
})
