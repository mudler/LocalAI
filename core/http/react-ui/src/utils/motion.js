// SPDX-License-Identifier: MIT
// Read at interaction time so an OS preference change takes effect immediately.
export function reducedMotion() {
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
}

export const scrollBehavior = () => reducedMotion() ? 'instant' : 'smooth'
