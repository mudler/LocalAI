import { useRef } from 'react'

// FadeSwap draws its children and, when sig changes after the first frame,
// draws them again with a short fade (a new element, so a replaced logo or
// headline does not jump). The first frame has no fade: what was already
// known is simply there. Under reduced motion the fade is instant.
// eslint-disable-next-line no-unused-vars
export default function FadeSwap({ sig, as: Tag = 'div', className = '', children, ...rest }) {
  const first = useRef(sig)
  const swapped = sig !== first.current
  return <Tag key={sig} className={`${className}${swapped ? ' fade-swap' : ''}`.trim()} {...rest}>{children}</Tag>
}
