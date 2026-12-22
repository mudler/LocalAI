import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react'
import { FITTED, clampPan, swipeStep, zoomAt } from '../../utils/viewerModel'

const DOUBLE_ZOOM = 2.5

// A picture fitted to the stage: wheel, pinch, double click or double tap to
// zoom, drag to pan, and a swipe on a fitted picture to step. The ref gives the
// toolbar zoomBy(factor) and fit(). The transform is set on the element, so a
// drag does not render the page.
const ZoomImage = forwardRef(function ZoomImage({ src, alt, onZoom, onSwipe, onError }, ref) {
  const stage = useRef(null)
  const img = useRef(null)
  const view = useRef(FITTED)
  const pointers = useRef(new Map())
  const gesture = useRef(null)
  const handlers = useRef({})
  handlers.current = { onZoom, onSwipe }

  const size = () => ({ stageW: stage.current.clientWidth, stageH: stage.current.clientHeight, w: img.current.offsetWidth, h: img.current.offsetHeight })
  const apply = (next) => {
    view.current = next
    img.current.style.transform = `translate(${next.x}px, ${next.y}px) scale(${next.scale})`
    stage.current.dataset.zoomed = next.scale > 1 ? 'true' : 'false'
    handlers.current.onZoom?.(next.scale)
  }
  const fromCentre = (x, y) => {
    const r = stage.current.getBoundingClientRect()
    return [x - r.left - r.width / 2, y - r.top - r.height / 2]
  }
  const zoom = (factor, x = 0, y = 0) => apply(zoomAt(view.current, factor, x, y, size()))

  useImperativeHandle(ref, () => ({ zoomBy: (f) => zoom(f), fit: () => apply(FITTED), scale: () => view.current.scale }))

  // Another picture starts fitted.
  useEffect(() => { apply(FITTED) }, [src])

  // The wheel listener is not passive: the page under must not scroll.
  useEffect(() => {
    const el = stage.current
    const onWheel = (e) => {
      e.preventDefault()
      zoom(Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.002)), ...fromCentre(e.clientX, e.clientY))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    const observer = new ResizeObserver(() => apply(clampPan(view.current, size())))
    observer.observe(el)
    return () => { el.removeEventListener('wheel', onWheel); observer.disconnect() }
  }, [])

  const spread = () => {
    const [a, b] = [...pointers.current.values()]
    return { d: Math.hypot(a.x - b.x, a.y - b.y) || 1, x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }
  }
  const down = (e) => {
    stage.current.setPointerCapture?.(e.pointerId)
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (pointers.current.size === 1) gesture.current = { x: e.clientX, y: e.clientY, pinched: false }
    else gesture.current = { ...gesture.current, pinched: true }
  }
  const move = (e) => {
    const last = pointers.current.get(e.pointerId)
    if (!last) return
    const before = pointers.current.size === 2 ? spread() : null
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    if (before) {
      const now = spread()
      const moved = { ...view.current, x: view.current.x + now.x - before.x, y: view.current.y + now.y - before.y }
      apply(zoomAt(moved, now.d / before.d, ...fromCentre(now.x, now.y), size()))
    } else if (view.current.scale > 1) {
      apply(clampPan({ ...view.current, x: view.current.x + e.clientX - last.x, y: view.current.y + e.clientY - last.y }, size()))
    }
  }
  const up = (e) => {
    if (!pointers.current.delete(e.pointerId)) return
    const g = gesture.current
    if (pointers.current.size > 0 || !g || g.pinched || e.type === 'pointercancel' || view.current.scale > 1) return
    const step = swipeStep(e.clientX - g.x, e.clientY - g.y)
    if (step) handlers.current.onSwipe?.(step)
  }
  const toggle = (e) => {
    if (view.current.scale > 1) apply(FITTED)
    else zoom(DOUBLE_ZOOM, ...fromCentre(e.clientX, e.clientY))
  }

  return (
    <div
      ref={stage} className="fv-zoom" data-testid="viewer-image-stage"
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up} onDoubleClick={toggle}
    >
      <img ref={img} className="fv-zoom__img" src={src} alt={alt} draggable="false" onError={onError} />
    </div>
  )
})

export default ZoomImage
