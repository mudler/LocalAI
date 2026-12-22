import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { MAX_PDF_PAGES } from './artifactViewerModel'

// The largest canvas of one page. Phones refuse larger ones or run out of
// memory on a few of them.
const MAX_CANVAS = 4 << 20

// The pages of a PDF, drawn on canvases by pdf.js. The frame of the browser's
// own viewer is not used: mobile browsers do not draw a PDF in a frame, and a
// blob document inherits the object-src of this page. Only the drawing and the
// text are read from the file: no link, form or script of it reaches the page.
export default function PdfPages({ data, name, onError }) {
  const { t } = useTranslation('addons')
  const [doc, setDoc] = useState(null)
  const scroller = useRef(null)
  const failed = useRef(onError)
  useEffect(() => { failed.current = onError })

  useEffect(() => {
    let over = false
    let task = null
    const open = async () => {
      // Loaded on demand: pdf.js is larger than the rest of the viewer.
      const { openPdf } = await import('./pdfDocument')
      if (over) return
      // The worker takes the buffer it is given, so it gets a copy.
      task = openPdf(data.slice())
      let pdf, first
      try {
        pdf = await task.promise
        first = await pdf.getPage(1)
      } catch {
        if (!over) failed.current('broken')
        return
      }
      const { width, height } = first.getViewport({ scale: 1 })
      if (!over) setDoc({ pdf, ratio: `${width} / ${height}` })
    }
    open().catch(() => { if (!over) failed.current('failed') })
    return () => {
      over = true
      setDoc(null)
      task?.destroy().catch(() => {})
    }
  }, [data])

  if (!doc) return <p className="ao-viewer__note" role="status" data-testid="artifact-viewer-loading">{t('artifact.loading')}</p>
  const total = doc.pdf.numPages
  return (
    <>
      <div className="ao-viewer__pdf" ref={scroller} tabIndex={0} role="group" aria-label={name} data-testid="artifact-viewer-pdf">
        {Array.from({ length: Math.min(total, MAX_PDF_PAGES) }, (_, i) => (
          <PdfPage key={i} pdf={doc.pdf} number={i + 1} ratio={doc.ratio} scroller={scroller}
            label={t('artifactViewer.pdfPage', { page: i + 1, total })} />
        ))}
      </div>
      {total > MAX_PDF_PAGES && <p className="ao-viewer__note" data-testid="artifact-viewer-truncated">{t('artifactViewer.pdfTruncated', { pages: MAX_PDF_PAGES })}</p>}
    </>
  )
}

// One page. It is drawn when it comes near the visible part and its canvas is
// let go when it leaves, so a long file does not hold every page in memory.
function PdfPage({ pdf, number, ratio, scroller, label }) {
  const box = useRef(null)
  const [near, setNear] = useState(false)
  const [text, setText] = useState('')
  const [broken, setBroken] = useState(false)
  const { t } = useTranslation('addons')

  useEffect(() => { box.current.style.aspectRatio = ratio }, [ratio])

  useEffect(() => {
    const observer = new IntersectionObserver(([entry]) => setNear(entry.isIntersecting), { root: scroller.current, rootMargin: '100% 0px' })
    observer.observe(box.current)
    return () => observer.disconnect()
  }, [scroller])

  useEffect(() => {
    if (!near) return undefined
    const holder = box.current
    const canvas = document.createElement('canvas')
    let over = false
    let drawing = null
    const draw = async () => {
      const page = await pdf.getPage(number)
      if (over) return
      const base = page.getViewport({ scale: 1 })
      holder.style.aspectRatio = `${base.width} / ${base.height}`
      const wanted = (holder.clientWidth / base.width) * Math.max(window.devicePixelRatio || 1, 2)
      const viewport = page.getViewport({ scale: Math.min(wanted, Math.sqrt(MAX_CANVAS / (base.width * base.height))) })
      canvas.width = Math.floor(viewport.width)
      canvas.height = Math.floor(viewport.height)
      drawing = page.render({ canvas, viewport })
      await drawing.promise
      if (over) return
      holder.appendChild(canvas)
      // For a screen reader: a canvas says nothing.
      const content = await page.getTextContent()
      if (!over) setText(content.items.map(item => item.str || '').join(' '))
    }
    draw().catch(() => { if (!over) setBroken(true) })
    return () => {
      over = true
      drawing?.cancel()
      canvas.remove()
      canvas.width = 0
      canvas.height = 0
      setText('')
      setBroken(false)
    }
  }, [pdf, number, near])

  return (
    <section className="ao-viewer__page" aria-label={label} data-testid="artifact-viewer-page">
      <div ref={box} className="ao-viewer__sheet" />
      {broken && <p className="ao-viewer__note" role="alert">{t('artifactViewer.broken')}</p>}
      <p className="ao-viewer__spoken">{text}</p>
    </section>
  )
}
