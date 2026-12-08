import { approvalState } from '../addons/approval.js'
import { validProposalId } from '../addons/slots.js'
import { PROPOSAL_SETTLED } from './proposalSettled.js'

// The route of the person's own add-on changes that wait for a confirmation.
export const WAITING_PATH = '/api/addons/proposals?state=pending'
// How often the list is read while nothing else asks for it: the same minute
// as the change proposals of the chats (hooks/usePendingChanges.js).
export const WAITING_POLL_MS = 60_000
// A view drew a held add-on change (the card of a chat): every list reads
// again unless it knows that proposal already.
export const PROPOSAL_WAITING = 'localai:addon-proposal-waiting'

// The rows of the list of changes that wait for the person (WaitingChanges):
// the pending proposals of GET /api/addons/proposals?state=pending (the route
// answers {proposals: [...]}) that can still be decided (not expired, not
// blocked, with the digest to confirm).
export function waitingRows(answer, now = Date.now()) {
  const list = answer && Array.isArray(answer.proposals) ? answer.proposals : []
  return list.filter(p => p && validProposalId(p.id) && typeof p.addonId === 'string' && p.addonId !== '' &&
    approvalState(p, now).canDecide)
}

// The answers that say "no waiting add-on changes here for this person": 404
// (no such route), 403 (add-ons refused) and 409 (add-ons off). Asking stops.
export function waitingOff(status) {
  return status === 403 || status === 404 || status === 409
}

export function announceProposalWaiting(id, target = globalThis) {
  if (!validProposalId(id)) return
  target.dispatchEvent?.(new CustomEvent(PROPOSAL_WAITING, { detail: { id } }))
}

// Keeps the list of waiting add-on changes fresh, by the rules of the change
// proposals of the chats: read at once, when the tab is shown again, every
// minute, when a change was decided (PROPOSAL_SETTLED) and when a view drew a
// held change the list does not know yet (PROPOSAL_WAITING). A row leaves when
// its five minutes are over, without a read. A 403, 404 or 409 stops every
// read. onRows gets each new list; stop() ends it all.
export function watchWaiting({
  read, onRows, win = globalThis, doc = globalThis.document, every = WAITING_POLL_MS, now = () => Date.now(),
  timers = globalThis,
}) {
  let stopped = false
  let seq = 0
  let raw = { proposals: [] }
  let rows = []
  let expiry = null
  let ctl = null

  const emit = () => {
    rows = waitingRows(raw, now())
    onRows(rows)
    if (expiry) timers.clearTimeout(expiry)
    expiry = null
    const ends = rows.map(p => approvalState(p, now()).expiresAt).filter(Number.isFinite)
    if (ends.length > 0) expiry = timers.setTimeout(() => { if (!stopped) emit() }, Math.max(0, Math.min(...ends) - now()) + 50)
  }

  const refresh = async () => {
    if (stopped) return
    const mine = ++seq
    ctl?.abort()
    ctl = typeof AbortController === 'undefined' ? null : new AbortController()
    try {
      const answer = await read(ctl ? { signal: ctl.signal } : {})
      if (stopped || mine !== seq) return
      raw = answer
      emit()
    } catch (e) {
      if (stopped || mine !== seq) return
      if (waitingOff(e?.status)) { raw = { proposals: [] }; emit(); stop(); return }
      // Any other failure keeps the list of the read before, without the ones
      // that ran out meanwhile; the next read tries again.
      emit()
    }
  }

  const onShow = () => { if (doc?.visibilityState === 'visible') refresh() }
  const onWaiting = (e) => {
    const id = e?.detail?.id
    if (!id || !rows.some(p => p.id === id)) refresh()
  }
  const interval = timers.setInterval(refresh, every)
  win?.addEventListener?.(PROPOSAL_SETTLED, refresh)
  win?.addEventListener?.(PROPOSAL_WAITING, onWaiting)
  doc?.addEventListener?.('visibilitychange', onShow)

  function stop() {
    if (stopped) return
    stopped = true
    ctl?.abort()
    timers.clearInterval(interval)
    if (expiry) timers.clearTimeout(expiry)
    win?.removeEventListener?.(PROPOSAL_SETTLED, refresh)
    win?.removeEventListener?.(PROPOSAL_WAITING, onWaiting)
    doc?.removeEventListener?.('visibilitychange', onShow)
  }

  refresh()
  return { refresh, stop }
}
