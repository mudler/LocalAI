// SPDX-License-Identifier: MIT
// Read at interaction time so an OS preference change takes effect immediately.
export function reducedMotion() {
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
}

export const scrollBehavior = () => reducedMotion() ? 'instant' : 'smooth'

// How a first message leaves Home for its new chat (hooks/useComposerTransition.js):
//   dock   view transitions: the composer goes down to the dock, the message
//          rises out of it, Home falls back
//   sweep  no View Transitions API: a cross-fade, with one sweep of light
//          along the edge of the composer
//   fade   less motion asked for: one short cross-fade when the chat opens
//   none   less motion and no API: the chat replaces Home at once
export function motionMode({ reduced = reducedMotion(), api = hasViewTransitions() } = {}) {
  if (reduced) return api ? 'fade' : 'none'
  return api ? 'dock' : 'sweep'
}

export function hasViewTransitions() {
  return typeof document !== 'undefined' && typeof document.startViewTransition === 'function'
}

// The modes that show the message on Home at the press, before the chat exists.
export const stagesOnPress = (mode) => mode === 'dock' || mode === 'sweep'
