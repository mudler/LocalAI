// Bringing the target of a hash into view. A target inside a closed <details>
// (an "Advanced" block) has no box to scroll to, so every disclosure above it
// opens first.

export function openAncestors(el) {
  for (let node = el; node; node = node.parentElement) {
    if (node.tagName === 'DETAILS') node.open = true
  }
}

export function revealById(id, doc = document) {
  const el = doc.getElementById(id)
  if (!el) return false
  openAncestors(el)
  el.scrollIntoView({ block: 'start' })
  return true
}
