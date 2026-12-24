// SPDX-License-Identifier: MIT
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { readSidebarCollapsed } from '../utils/sidebarState'
import { reducedMotion } from '../utils/motion'

// Measure the icons, not their rows: the padding and alignment also change.
// The content column can be centred or full width depending on the route.
function positions() {
  const points = new Map()
  const remember = (element, anchor = element) => {
    if (!anchor?.getClientRects().length) return
    const { left, top } = anchor.getBoundingClientRect()
    // Pinned groups carry their dividers. Their buttons move within the group.
    const group = element.parentElement?.closest('.sidebar-nav--bottom, .sidebar-footer')
    points.set(element, { left, top: top - (points.get(group)?.top ?? 0) })
  }
  const sidebar = document.getElementById('app-sidebar')
  sidebar?.querySelectorAll('.sidebar-nav--bottom, .sidebar-footer').forEach(group => remember(group))
  sidebar?.querySelectorAll('.nav-item:not(.nav-item--sub)').forEach(row => {
    const icon = row.querySelector('.nav-icon')
    if (icon) remember(row, icon)
  })
  for (const [control, anchor] of [
    ['.sidebar-user-link', '.sidebar-user-avatar, .sidebar-user-avatar-icon'],
    ['.language-switcher-trigger', '.lai-icon'],
    ['.sidebar-footer > .theme-toggle', '.theme-toggle__icon'],
  ]) {
    const button = sidebar?.querySelector(control)
    if (button) remember(button, button.querySelector(anchor) || button)
  }
  remember(sidebar?.querySelector('.sidebar-chats__new'))
  const page = document.querySelector('.page-transition')
  if (page) remember(page, page.querySelector('.home-col, .cx-dock__in, .page') || page)
  return points
}

export default function useSidebarMotion() {
  const [collapsed, setCollapsed] = useState(readSidebarCollapsed)
  const before = useRef(null)
  useEffect(() => {
    const handler = e => {
      // The Home-to-chat handoff already moves the rail in its own snapshots.
      const animate = !document.documentElement.hasAttribute('data-handoff') &&
        !reducedMotion() && window.matchMedia?.('(min-width: 1024px)').matches
      before.current = animate ? positions() : null
      setCollapsed(e.detail.collapsed)
    }
    window.addEventListener('sidebar-collapse', handler)
    return () => window.removeEventListener('sidebar-collapse', handler)
  }, [])

  useLayoutEffect(() => {
    const previous = before.current
    before.current = null
    if (!previous || reducedMotion() || document.documentElement.hasAttribute('data-handoff')) return
    // Lay out the new page once. Batch reads before writing any transforms.
    const next = positions()
    const tokens = getComputedStyle(document.documentElement)
    const duration = parseFloat(tokens.getPropertyValue('--dur-slow'))
    const easing = tokens.getPropertyValue('--ease-in-out').trim()
    const animations = []
    for (const [element, rect] of next) {
      const old = previous.get(element)
      if (!old || !element.animate) continue
      const dx = old.left - rect.left
      const dy = element.classList.contains('page-transition') ? 0 : old.top - rect.top
      if (!dx && !dy) continue
      animations.push(element.animate(
        [{ translate: `${dx}px ${dy}px` }, { translate: '0px 0px' }],
        { duration, easing },
      ))
    }
    return () => animations.forEach(animation => animation.cancel())
  }, [collapsed])
  return collapsed
}
