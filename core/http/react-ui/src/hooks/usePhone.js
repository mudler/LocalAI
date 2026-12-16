import { useEffect, useState } from 'react'

const QUERY = '(max-width: 640px)'

// True below the phone breakpoint of the Models page (640 px), where a
// popover becomes a bottom sheet and the toolbar keeps only the search and
// one Filters button. It follows the window, so a rotation or a resize moves
// the controls between the two places.
export function usePhone() {
  const read = () => typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia(QUERY).matches
  const [phone, setPhone] = useState(read)
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return undefined
    const mq = window.matchMedia(QUERY)
    const onChange = () => setPhone(mq.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])
  return phone
}
