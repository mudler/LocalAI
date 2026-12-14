// The setup page that one add-on holds. The server tells administrators about
// it (GET /api/addons/apps, `setup`); this says what the browser does with it.

import { queueOutcome } from './addonQueue.js'
import { noteSetupPrompt } from './setupPrompt.js'

const ID = '[a-z][a-z0-9-]{0,63}'
const ONLY_ID = new RegExp(`^${ID}$`)

// The path to open, or ''. The server builds it from the verified manifest; it
// is checked again so that nothing but a page of the add-on it names is opened.
export function setupTarget(setup) {
  const { addonId, path } = setup || {}
  if (typeof addonId !== 'string' || !ONLY_ID.test(addonId) || typeof path !== 'string') return ''
  return new RegExp(`^/app/addons/${addonId}/${ID}$`).test(path) ? path : ''
}

// What the home page does: 'redirect' to the page, say it is 'unfinished',
// say it is 'unavailable', or 'none'. It redirects once per tab session
// (`redirected`), so a setup page that sends the person home cannot hold them
// in a loop, and not when the home address was opened for something else
// (`intent`).
export function homeSetupAction({ setup, redirected = false, skipped = false, intent = false }) {
  if (!setupTarget(setup) || setup.pending !== true || skipped) return 'none'
  if (setup.available !== true) return 'unavailable'
  return redirected || intent ? 'unfinished' : 'redirect'
}

// The one redirect is remembered for the tab's session, so a full load of the
// home address (a plain link, location.href, a reload) cannot start it again.
const REDIRECT_KEY = 'localai_setup_redirected'
const redirects = new Set()
const redirectKey = (user, addonId) => `${REDIRECT_KEY}:${user || ''}:${addonId}`
export function wasRedirected(user, addonId) {
  const key = redirectKey(user, addonId)
  if (redirects.has(key)) return true
  try { return sessionStorage.getItem(key) === '1' } catch { return false }
}
export function rememberRedirect(user, addonId) {
  const key = redirectKey(user, addonId)
  redirects.add(key)
  try { sessionStorage.setItem(key, '1') } catch { /* this page remembers */ }
}

// After an administrator approves an install or an upgrade here, the setup
// page of that add-on opens as soon as it can, unless they have moved on: the
// move would lose what they are doing. The wait is kept in memory only, so a
// full load ends it too. The home page still redirects in the usual way.
const APPROVAL_MS = 2 * 60 * 1000
export const APPROVED_EVENT = 'localai:addon-approved'
const approvals = new Map() // `${user}:${addonId}` -> when
let approvalUser = ''
let moves = 0

export const setApprovalUser = (user) => { approvalUser = user || '' }
export function approvedAddons() {
  const since = Date.now() - APPROVAL_MS
  const own = `${approvalUser}:`
  return [...approvals].filter(([key, at]) => key.startsWith(own) && at > since).map(([key]) => key.slice(own.length))
}
export function noteApproval(addonId) {
  approvals.set(`${approvalUser}:${addonId}`, Date.now())
  globalThis.window?.dispatchEvent(new Event(APPROVED_EVENT))
}
export const dropApproval = (addonId) => { approvals.delete(`${approvalUser}:${addonId}`) }
// Another page, or typing on this one: nothing waits any more, and an answer
// still on its way is not noted.
export function userMoved() {
  moves += 1
  approvals.clear()
}

// The path to open for an approved add-on, or ''.
export function approvalTarget({ setup, approved: ids = [], redirected = false, skipped = false }) {
  const path = setupTarget(setup)
  if (!path || !ids.includes(setup.addonId) || redirected || skipped) return ''
  return setup.pending === true && setup.available === true ? path : ''
}

// The host-grants client, telling `note` which approvals the owner took.
export function trackApprovals(api, note = noteApproval, installed = noteSetupPrompt) {
  return {
    ...api,
    async install(body, signal) {
      const sentAt = moves
      const out = await api.install(body, signal)
      if (moves === sentAt) note(body.addonId)
      return out
    },
    async queue(body, signal) {
      const sentAt = moves
      const out = await api.queue(body, signal)
      for (const { addonId } of queueOutcome(body.items, out).queued) {
        if (moves === sentAt) note(addonId)
        if (body.items.some(i => i.addonId === addonId && i.action === 'install')) installed(addonId)
      }
      return out
    },
  }
}

// "Skip for now" lasts as long as the tab's session.
const SKIP_KEY = 'localai_setup_skipped'
const skipped = new Set()
export function isSetupSkipped(addonId) {
  if (skipped.has(addonId)) return true
  try { return sessionStorage.getItem(SKIP_KEY) === addonId } catch { return false }
}
export function skipSetup(addonId) {
  skipped.add(addonId)
  try { sessionStorage.setItem(SKIP_KEY, addonId) } catch { /* this page remembers */ }
}
