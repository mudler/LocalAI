// Drawing and letting go of one page of a PDF. No JSX, so the node unit tests
// drive it with a document of their own.

// The largest canvas of one page. Phones refuse larger ones or run out of
// memory on a few of them.
export const MAX_CANVAS = 4 << 20

// What pdf.js says about a file that will not open however often it is asked.
// Everything else (the worker or a part of pdf.js did not load) can be retried.
const BAD_FILE = new Set(['InvalidPDFException', 'PasswordException'])
export const openProblem = (error) => (BAD_FILE.has(error?.name) ? 'broken' : 'failed')

// Draws page `number` into `holder` at its width and returns the release,
// which takes the canvas away and lets pdf.js drop what it decoded.
export function drawPage({ pdf, number, holder, canvas, pixelRatio = 1, onText, onError }) {
  let over = false
  let page = null
  let drawing = null
  const draw = async () => {
    page = await pdf.getPage(number)
    if (over) return
    const base = page.getViewport({ scale: 1 })
    holder.style.aspectRatio = `${base.width} / ${base.height}`
    const wanted = (holder.clientWidth / base.width) * Math.max(pixelRatio, 2)
    const viewport = page.getViewport({ scale: Math.min(wanted, Math.sqrt(MAX_CANVAS / (base.width * base.height))) })
    canvas.width = Math.floor(viewport.width)
    canvas.height = Math.floor(viewport.height)
    drawing = page.render({ canvas, viewport })
    await drawing.promise
    if (over) return
    holder.appendChild(canvas)
    // For a screen reader: a canvas says nothing.
    const content = await page.getTextContent()
    if (!over) onText(content.items.map(item => item.str || '').join(' '))
  }
  const done = draw().catch(() => { if (!over) onError() })
  return () => {
    over = true
    drawing?.cancel()
    canvas.remove()
    canvas.width = 0
    canvas.height = 0
    // Decoded images and operator lists stay with the page until this. pdf.js
    // refuses while a render runs, so it waits for the cancelled one.
    done.then(() => page?.cleanup())
  }
}
