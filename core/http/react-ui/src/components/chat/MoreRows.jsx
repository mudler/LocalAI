import { useEffect, useRef } from 'react'
// eslint-disable-next-line no-unused-vars
import Button from '../ui/Button'

// The end of a long list that draws a page at a time: a button that asks for
// the next page, pressed by itself when it scrolls into view. count is what is
// drawn now: a new count watches again, so a button still in view goes on.
export default function MoreRows({ count, onMore, label, testId }) {
  const ref = useRef(null)
  const more = useRef(onMore)
  more.current = onMore
  useEffect(() => {
    if (!ref.current || typeof IntersectionObserver === 'undefined') return undefined
    const io = new IntersectionObserver(([e]) => { if (e.isIntersecting) { io.disconnect(); more.current() } })
    io.observe(ref.current)
    return () => io.disconnect()
  }, [count])
  return (
    <li ref={ref} className="cx-more-rows">
      <Button size="sm" variant="ghost" onClick={() => more.current()} data-testid={testId}>{label}</Button>
    </li>
  )
}
