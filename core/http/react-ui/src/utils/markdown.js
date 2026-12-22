import { marked, Marked } from 'marked'
import DOMPurify from 'dompurify'
import 'katex/dist/katex.min.css'
import hljs from './hljs'
import { copyToClipboard } from './clipboard'
import { iconHtml } from './iconHtml'
import { mathExtension, MATH_SANITIZE } from './markdownMath'

// marked 15 has no `highlight` option: highlighting is done by highlightAll,
// over the <pre><code> blocks of the rendered answer.
const OPTIONS = {
  breaks: true,
  gfm: true,
}
marked.setOptions(OPTIONS)

// Math gets its own instance: marked.use() would change the shared global
// parser, and the shared-project renderer (sharedMarkdown.js) allows no
// KaTeX markup.
const withMath = new Marked(OPTIONS, mathExtension())

export function renderMarkdown(text) {
  if (!text) return ''
  const html = withMath.parse(text)
  return DOMPurify.sanitize(html, MATH_SANITIZE)
}

// Recursively pull the human-readable text out of a marked token, dropping the
// syntax that carries it. Link/image tokens keep their label and lose the URL;
// code keeps its literal content; raw HTML is dropped rather than leaked as
// angle-bracket noise into a table cell.
function tokenToPlainText(token) {
  if (!token) return ''
  switch (token.type) {
    case 'space':
    case 'hr':
    case 'br':
    case 'html':
      return ' '
    case 'code':
    case 'codespan':
    case 'image':
      return token.text || ''
    case 'list':
      return (token.items || []).map(tokenToPlainText).join(' ')
    case 'table':
      return [...(token.header || []), ...(token.rows || []).flat()]
        .map(tokenToPlainText)
        .join(' ')
    default:
      break
  }
  if (Array.isArray(token.tokens) && token.tokens.length > 0) {
    return token.tokens.map(tokenToPlainText).join('')
  }
  return token.text || ''
}

// Reduce Markdown to a single line of readable plain text. Used by the
// truncated one-line description cells and their `title` tooltips, where
// rendering real Markdown would turn a leading `#` into an <h1> and wreck the
// row rhythm. Output lands in JSX text nodes, so React escapes it.
export function stripMarkdown(text) {
  if (!text) return ''
  let plain
  try {
    plain = marked.lexer(text).map(tokenToPlainText).join(' ')
  } catch {
    // A malformed gallery description must never break the row it labels.
    plain = text
  }
  return plain.replace(/\s+/g, ' ').trim()
}

export function highlightAll(element) {
  if (!element) return
  element.querySelectorAll('pre code').forEach((block) => {
    hljs.highlightElement(block)
  })
}

// Decorate each (not-yet-enhanced) <pre> code block in `element` with a header
// bar carrying the language label and a copy button. Idempotent: re-running on
// the same DOM (e.g. while streaming) only touches new blocks. Copy clicks are
// handled by a single delegated document listener (registered below).
//
// options.copyLabel puts a word next to the copy icon. options.downloadLabel
// adds a Download button, and options.previewLabel an "Open preview" button
// on the blocks for which options.canPreview(pre, lang, text) says yes. The
// page owns what those buttons do: it listens for clicks on
// .code-download-btn and .code-preview-btn.
// options.selector limits which blocks count (the chat page leaves out the
// plain output boxes of tool results).
export function enhanceCodeBlocks(element, options = {}) {
  if (!element) return
  const { copyLabel, downloadLabel, previewLabel, canPreview, selector = 'pre:not([data-enhanced])' } = options
  const withLabel = (btn, icon, label) => {
    btn.innerHTML = iconHtml(icon)
    if (!label) return
    const span = document.createElement('span')
    span.textContent = label
    btn.appendChild(span)
  }
  const button = (className, icon, label, text) => {
    const b = document.createElement('button')
    b.type = 'button'
    b.className = className
    b.setAttribute('aria-label', label)
    withLabel(b, icon, text)
    return b
  }
  element.querySelectorAll(selector).forEach((pre) => {
    pre.setAttribute('data-enhanced', '1')
    const code = pre.querySelector('code')
    const langMatch = code && code.className.match(/language-([\w+#.-]+)/)
    const lang = langMatch ? langMatch[1] : 'text'
    const wrap = document.createElement('div')
    wrap.className = 'code-block'
    const head = document.createElement('div')
    head.className = 'code-block__head'
    const label = document.createElement('span')
    label.className = 'code-block__lang'
    label.textContent = lang
    head.appendChild(label)
    head.appendChild(button('code-copy-btn', 'copy', 'Copy code', copyLabel))
    if (downloadLabel) head.appendChild(button('code-download-btn', 'download', downloadLabel))
    if (previewLabel && canPreview?.(pre, langMatch ? lang : '', code ? code.textContent : '')) {
      head.appendChild(button('code-preview-btn', 'eye', previewLabel, previewLabel))
    }
    pre.parentNode.insertBefore(wrap, pre)
    wrap.appendChild(head)
    wrap.appendChild(pre)
  })
}

// Swap only the icon, so a label next to it stays.
function setButtonIcon(btn, name) {
  const svg = btn.querySelector('svg')
  if (svg) svg.outerHTML = iconHtml(name)
  else btn.innerHTML = iconHtml(name)
}

// One delegated handler for every code-copy button, anywhere in the app.
if (typeof document !== 'undefined' && !window.__codeCopyDelegate) {
  window.__codeCopyDelegate = true
  document.addEventListener('click', async (e) => {
    const btn = e.target.closest?.('.code-copy-btn')
    if (!btn) return
    const code = btn.closest('.code-block')?.querySelector('pre code')
    if (!code) return
    const ok = await copyToClipboard(code.innerText)
    if (!ok) return
    setButtonIcon(btn, 'check')
    btn.classList.add('code-copy-btn--ok')
    setTimeout(() => {
      setButtonIcon(btn, 'copy')
      btn.classList.remove('code-copy-btn--ok')
    }, 2000)
  })
}
