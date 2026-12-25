// SPDX-License-Identifier: MIT
// The idle life of Home (hooks/useHomeIdle.js): the edge of the composer
// breathes, the mark floats and the empty box offers example prompts. It is
// decoration, so it yields to everything else: it stops while the person
// types, while the page is hidden and while a message is leaving, and it is
// off for a person who asked for less motion.

// How long after the last key the page counts as idle again, with an empty box.
export const IDLE_RESUME_MS = 6000
// How long one example prompt stays.
export const IDLE_CYCLE_MS = 4000

// 'off' (nothing is drawn), 'paused' (drawn, standing still) or 'on'.
export function idleState({ reduced = false, hidden = false, typing = false, hasText = false, departing = false } = {}) {
  if (reduced) return 'off'
  return hidden || typing || hasText || departing ? 'paused' : 'on'
}

// The prompts the empty box goes through: the box's own hint first, then the
// examples, without blanks or repeats.
export function promptCycle(base, examples = []) {
  const out = []
  for (const p of [base, ...(Array.isArray(examples) ? examples : [])]) {
    const text = typeof p === 'string' ? p.trim() : ''
    if (text && !out.includes(text)) out.push(text)
  }
  return out
}

export function nextPrompt(index, count) {
  return count > 1 ? (index + 1) % count : 0
}

// Whether the box may change its hint now: only when idle, empty and with
// more than one prompt to show.
export function cycles(state, count) {
  return state === 'on' && count > 1
}
