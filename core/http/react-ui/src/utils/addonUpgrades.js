// The add-on upgrades this browser started, kept outside any page so a running
// upgrade survives a change of route and shows up in the Activity page.
//
// The add-on owner keeps its own operation journal; the page only follows it.
// This store does not decide anything: it submits the administrator's upgrade
// with the operation identity discipline of the other add-on actions (one
// identity per action, never a second submit after an unknown outcome), reads
// the operation until it settles, and keeps what it saw so a list can show it.
//
// Disconnecting only detaches the observer; accepted work belongs to the owner.
import { createActionBook, effectOutcome } from '../components/addons/actionBook.js'
import { runLifecycle, settleOperation } from '../components/addons/lifecycleFlow.js'
import { PUBLISHER_REFUSALS } from '../components/addons/errors.js'
import { HOST_FAILURES, updateErrorKey, updateView, upgradeBody } from '../components/addons/updateState.js'
import { AddonsError } from './addonsApi.js'
import { endedAsCancelled, upgradeStatusFields } from './addonUpgradeRows.js'

// How far along an operation phase is, for the progress bar. The owner reports
// phases, not percentages.
const PHASE_PROGRESS = {}
const MAX_RECORDS = 50
const POLL_MS = 2000
// An upgrade can wait on the shared queue behind others: follow it for an hour.
const POLL_ATTEMPTS = 1800

export function phaseProgress(phase) {
  return PHASE_PROGRESS[phase] || 0
}

export function createUpgradeStore({ now = Date.now, waits, sleep, book = createActionBook() } = {}) {
  let snapshot = { live: [], records: [] }
 let scope = ""
 let storage = null
 let epoch = 0
  const listeners = new Set()
  const controllers = new Map()
  const cancelled = new Set()
  // Upgrades whose cancel this browser asked of the server.
  const cancelRequested = new Set()
  // The wait of each followed upgrade, so "check now" can end it early.
  const wakers = new Map()
  const sleepOf = (jobID) => sleep || wakeableSleep(jobID)
  const wakeableSleep = (jobID) => (ms, signal) => new Promise((resolve, reject) => {
    const done = () => { clearTimeout(timer); wakers.delete(jobID); resolve() }
    const timer = setTimeout(done, ms)
    wakers.set(jobID, done)
    if (signal) {
      signal.addEventListener('abort', () => {
        clearTimeout(timer)
        wakers.delete(jobID)
        reject(new DOMException('Aborted', 'AbortError'))
      }, { once: true })
    }
  })
  const pollWaits = waits || Array.from({ length: POLL_ATTEMPTS }, () => POLL_MS)

  const emit = (next) => {
    snapshot = next
    if (storage && scope) { try { storage.setItem(`addon-upgrades:${scope}`, JSON.stringify(next.live.map(({ addonId, operationId, jobID, fromVersion, toVersion, name, startedAt, baseGeneration, galleryJobId, kind, key }) => ({ addonId, operationId, jobID, fromVersion, toVersion, name, startedAt, baseGeneration, galleryJobId, kind, key })))) } catch { /* unavailable storage only loses observer recovery */ } }
    for (const listener of listeners) listener()
  }
  const patch = (jobID, fields) => {
    emit({ ...snapshot, live: snapshot.live.map(op => (op.jobID === jobID ? { ...op, ...fields } : op)) })
  }
  const settle = (jobID, record) => {
    const live = snapshot.live.filter(op => op.jobID !== jobID)
    emit({ live, records: [{ ...record, jobID, finishedAt: new Date(now()).toISOString() }, ...snapshot.records].slice(0, MAX_RECORDS) })
  }
  // What an owner status says about the entry: queued while it waits on the
  // shared queue, the job to cancel it by, and whether it can still be stopped.
  const applyStatus = (jobID, status) => {
    const prev = snapshot.live.find(op => op.jobID === jobID)
    if (prev && status && status.phase) patch(jobID, upgradeStatusFields(status, prev))
  }
  const trackPhases = (api, jobID) => ({
    ...api,
    async operationStatus(...args) {
      const status = await api.operationStatus(...args)
      applyStatus(jobID, status)
      return status
    },
  })

  const expireAttempt = (current, { jobID, addon, key, operationId }) => {
    if (current()) return false
    // A later session may already hold the same add-on and generation key.
    if (book.pending(addon.id)?.operationId === operationId) book.resolve(addon.id, key)
    if (snapshot.live.some(op => op.jobID === jobID)) {
      emit({ ...snapshot, live: snapshot.live.filter(op => op.jobID !== jobID) })
    }
    return true
  }

  const store = {
    bind(api, principal, persistence) {
      if (scope === principal && storage === persistence) return
      const previous = scope
      epoch += 1
      for (const controller of controllers.values()) controller.abort()
      controllers.clear()
      book.clear()
      if (!principal && storage && previous) { try { storage.removeItem(`addon-upgrades:${previous}`) } catch { /* storage unavailable */ } }
      scope = principal
      storage = persistence
      snapshot = { live: [], records: [] }
      for (const listener of listeners) listener()
      if (!scope || !storage) return
      let pending = []
      try { pending = JSON.parse(storage.getItem(`addon-upgrades:${scope}`) || "[]") } catch { return }
      if (!Array.isArray(pending)) return
      for (const op of pending.slice(0, 20)) {
        if (!op.operationId || !op.addonId) continue
        const key = typeof op.key === 'string' && op.key ? op.key : `upgrade:${op.addonId}:${op.baseGeneration}`
        const kind = op.kind === 'approval' ? 'approval' : 'upgrade'
        book.restore(op.addonId, { key, operationId: op.operationId })
        const controller = new AbortController()
        controllers.set(op.jobID, controller)
        emit({ ...snapshot, live: [...snapshot.live, { ...op, key, kind, isAddon: true, taskType: "upgrade", state: "running", progress: 0, cancellable: false }] })
        void store.follow(api, { jobID: op.jobID, addon: { id: op.addonId, generation: op.baseGeneration }, operationId: op.operationId, key, controller, submit: false, opKind: kind, toVersion: op.toVersion })
      }
    },

    // Logout must not rely on a React state update before navigation, and may
    // run before this store has bound a principal. Clear only our namespace.
    clearSession(persistence) {
      store.bind(null, '', null)
      try {
        const keys = Array.from({ length: persistence?.length || 0 }, (_, i) => persistence.key(i))
        for (const key of keys) if (key?.startsWith('addon-upgrades:')) persistence.removeItem(key)
      } catch { /* blocked storage must not prevent logout */ }
    },

    subscribe(listener) {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    getSnapshot: () => snapshot,

    // Upgrades one installed add-on (the record of `addons-installed`). Never
    // throws: resolves { ok, message, outcome } where message is the key of the
    // words of a failure (see updateErrorKey) and is empty on success.
    async start(api, addon, { current = () => true } = {}) {
      if (!current()) return null
      const view = updateView(addon && addon.update)
      if (!view.canUpgrade || !addon.digest) return { ok: false, outcome: 'invalid', message: 'incompatible' }
      if (snapshot.live.some(op => op.addonId === addon.id && op.state !== 'failed')) return { ok: false, outcome: 'busy', message: 'operation_conflict' }
      return store.launch(api, addon, { key: `upgrade:${addon.id}:${addon.generation}`, fingerprint: `${addon.digest}>${view.digest}`, toVersion: view.version, kind: 'upgrade', current })
    },

    // An upgrade the administrator approved in the host access dialog. It is
    // the same operation as the plain upgrade (one operation of the add-on on
    // the shared queue, followed here), only the write is the approval's:
    // `send(operationId, signal)` queues it and answers the accepted status
    // with the job. `key` and `fingerprint` name the request, so another
    // approval of the same add-on never reuses this identity.
    async startApproved(api, addon, { key, fingerprint, version, send, current = () => true }) {
      if (!current()) return null
      if (snapshot.live.some(op => op.addonId === addon.id && op.state !== 'failed')) return { ok: false, outcome: 'busy', message: 'operation_conflict' }
      return store.launch(api, addon, { key, fingerprint, toVersion: version, kind: 'approval', send, current })
    },

    async launch(api, addon, { key, fingerprint, toVersion, kind: opKind, send, current }) {
      // The identity belongs to one request. A held one that was asked for
      // another candidate (a newer check) is dropped: the owner would answer
      // the reused ID with an operation conflict.
      const held = book.pending(addon.id)
      if (held && held.key === key && !held.unknown && held.meta && held.meta.fingerprint !== fingerprint) book.resolve(addon.id, key)
      const begun = book.begin(addon.id, key, { fingerprint })
      const name = addon.title || addon.id
      const base = {
        addonId: addon.id,
        id: addon.id,
        name,
        fullName: addon.id,
        isAddon: true,
        taskType: 'upgrade',
        baseGeneration: addon.generation,
        fromVersion: addon.version || '',
        toVersion,
        kind: opKind,
        key,
        startedAt: new Date(now()).toISOString(),
      }
      const withoutOld = snapshot.live.filter(op => op.addonId !== addon.id)
      if (begun.blocked) {
        const jobID = `addon:${addon.id}:${begun.operationId}`
        emit({ ...snapshot, live: [...withoutOld, { ...base, jobID, operationId: begun.operationId, state: 'failed', unknown: true, error: 'unknownOutcome', errorKey: 'unknownOutcome' }] })
        return { ok: false, outcome: 'blocked', message: 'unknownOutcome' }
      }
      const operationId = begun.operationId
      const jobID = `addon:${addon.id}:${operationId}`
      const controller = new AbortController()
      controllers.set(jobID, controller)
      emit({
        ...snapshot,
        live: [...withoutOld, { ...base, jobID, operationId, state: 'running', phase: 'submitting', progress: 0, cancellable: false, error: '', errorKey: '' }],
      })
      return store.follow(api, { jobID, addon, operationId, key, controller, submit: true, current, send, opKind, toVersion })
    },

    // Runs the submit (or, with submit false, only reads the earlier operation)
    // and turns its end into the entry of a list.
    async follow(api, { jobID, addon, operationId, key, controller, submit, current = () => true, send, opKind = 'upgrade', toVersion = '' }) {
      const followingEpoch = epoch
      const signal = controller.signal
      const tracked = trackPhases({ ...api, operationStatus: async (...args) => {
        if (!current()) throw new DOMException('Aborted', 'AbortError')
        const status = await api.operationStatus(...args)
        if (!current()) throw new DOMException('Aborted', 'AbortError')
        return status
      } }, jobID)
      const expired = () => expireAttempt(current, { jobID, addon, key, operationId })
      try {
        let outcome
        // While the add-on service does not answer, the entry says that it
        // waits for it and when it asks again, instead of looking stuck.
        const onWait = ({ unavailable, waitMs }) => {
          const waiting = unavailable ? { since: snapshot.live.find(op => op.jobID === jobID)?.waiting?.since || now(), nextMs: waitMs } : null
          patch(jobID, { waiting })
        }
        if (submit) {
          const out = await runLifecycle(tracked, {
            operationId, addonId: addon.id, signal, waits: pollWaits, sleep: sleepOf(jobID), onWait,
            submit: () => {
              if (send) return Promise.resolve(send(operationId, signal)).then((status) => { applyStatus(jobID, status); return status })
              const body = upgradeBody(addon, operationId)
              if (!body) return Promise.reject(new AddonsError({ kind: 'invalid' }))
              return api.updates.upgrade(addon.id, body, signal).then((status) => { applyStatus(jobID, status); return status })
            },
          })
          outcome = out.outcome
        } else {
          outcome = (await settleOperation(tracked, { operationId, addonId: addon.id, signal, waits: pollWaits, sleep: sleepOf(jobID), onWait })).outcome
        }
        if (expired()) return null
        let verified
        if (outcome === 'completed') {
          try {
            const now2 = (await api.installed(signal)).find(a => a.id === addon.id)
            verified = Boolean(now2) && (opKind === 'approval' ? now2.version === toVersion : now2.generation > addon.generation)
          } catch (e) {
            if (e && e.name === 'AbortError') throw e
            verified = undefined
          }
        }
        if (followingEpoch !== epoch) return { ok: false, outcome: "detached", message: "" }
        if (expired()) return null
        return store.conclude(jobID, addon, key, effectOutcome(outcome, verified), operationId)
      } catch (e) {
        if (expired()) return null
        if (followingEpoch !== epoch) return { ok: false, outcome: "detached", message: "" }
        if (e && e.name === 'AbortError' && cancelled.has(jobID)) return store.afterCancel(api, { jobID, addon, operationId, key, current })
        const kind = e && e.kind ? e.kind : 'unavailable'
        if (kind === 'denied' || kind === 'invalid' || kind === 'auth' || kind === 'operation_not_found') book.resolve(addon.id, key)
        if (kind === 'operation_not_found') {
          // The owner no longer knows this operation (it started under another
          // login, or the journal moved on). A saved entry would poll it
          // forever, so drop it and let the caller say that the status is gone.
          emit({ ...snapshot, live: snapshot.live.filter(op => op.jobID !== jobID) })
          return { ok: false, outcome: kind, message: 'operationNotFound' }
        }
        const errorKey = updateErrorKey(e && e.kind ? e : { kind })
        patch(jobID, { state: 'failed', cancellable: false, error: errorKey, errorKey, unknown: errorKey === 'unknownOutcome' })
        if (errorKey === 'unknownOutcome') book.markUnknown(addon.id, key)
        return { ok: false, outcome: kind, message: errorKey }
      } finally {
        controllers.delete(jobID)
      }
    },

    conclude(jobID, addon, key, outcome, operationId) {
      if (outcome === 'unknown') {
        book.markUnknown(addon.id, key)
        patch(jobID, { state: 'failed', cancellable: false, unknown: true, error: 'unknownOutcome', errorKey: 'unknownOutcome' })
        return { ok: false, outcome, message: 'unknownOutcome' }
      }
      book.resolve(addon.id, key)
      if (outcome === 'completed') {
        const op = snapshot.live.find(o => o.jobID === jobID)
        settle(jobID, { ...op, outcome: 'completed', state: undefined })
        return { ok: true, outcome, message: '' }
      }
      // Cancelled while it waited, or stopped after this browser asked: not a failure.
      const failed = snapshot.live.find(o => o.jobID === jobID)
      if (failed && endedAsCancelled(failed.failureCode, { requested: cancelRequested.has(jobID) })) {
        cancelRequested.delete(jobID)
        settle(jobID, { ...failed, outcome: 'cancelled', state: undefined })
        return { ok: false, outcome: 'cancelled', message: 'canceled' }
      }
      const code = failed?.failureCode
      const failure = HOST_FAILURES.has(code) || PUBLISHER_REFUSALS.has(code) ? code : 'upgrade_failed'
      const errorKey = outcome === 'not_applied' ? 'operation_conflict' : failure
      patch(jobID, { state: 'failed', cancellable: false, unknown: false, error: errorKey, errorKey, operationId })
      return { ok: false, outcome, message: errorKey }
    },

    // After the request was aborted by a cancel: what did the owner end up with?
    async afterCancel(api, { jobID, addon, operationId, key, current = () => true }) {
      cancelled.delete(jobID)
      const expired = () => expireAttempt(current, { jobID, addon, key, operationId })
      if (expired()) return null
      let outcome = 'unknown'
      try {
        outcome = (await settleOperation(api, { operationId, addonId: addon.id, waits: [] })).outcome
      } catch { /* an unreadable status stays unknown */ }
      if (expired()) return null
      const op = snapshot.live.find(o => o.jobID === jobID)
      if (outcome === 'completed') {
        book.resolve(addon.id, key)
        settle(jobID, { ...op, outcome: 'completed' })
        return { ok: true, outcome, message: '' }
      }
      if (outcome === 'failed') {
        book.resolve(addon.id, key)
        settle(jobID, { ...op, outcome: 'cancelled' })
        return { ok: false, outcome: 'cancelled', message: 'canceled' }
      }
      book.markUnknown(addon.id, key)
      patch(jobID, { state: 'failed', cancellable: false, unknown: true, error: 'unknownOutcome', errorKey: 'unknownOutcome' })
      return { ok: false, outcome: 'unknown', message: 'unknownOutcome' }
    },

    // Ends the wait of a followed upgrade, so its operation is read now. False
    // when it is not waiting.
    checkNow(jobID) {
      const wake = wakers.get(jobID)
      if (!wake) return false
      wake()
      return true
    },

    // `remote(galleryJobId)` cancels the job on the server (it works while the
    // upgrade waits and while it downloads); the follow goes on and reads how
    // the owner ended it. Without a known job the follow is only aborted.
    cancel(jobID, remote) {
      const op = snapshot.live.find(o => o.jobID === jobID)
      if (!op || !op.cancellable) return false
      if (op.galleryJobId && typeof remote === 'function') {
        cancelRequested.add(jobID)
        patch(jobID, { state: 'cancelling', cancellable: false })
        new Promise((resolve) => resolve(remote(op.galleryJobId))).catch(() => {
          cancelRequested.delete(jobID)
          if (snapshot.live.find(o => o.jobID === jobID)?.state === 'cancelling') patch(jobID, { state: 'running', cancellable: true })
        })
        return true
      }
      const controller = controllers.get(jobID)
      if (!controller) return false
      cancelled.add(jobID)
      patch(jobID, { state: 'cancelling', cancellable: false })
      controller.abort()
      return true
    },

    // Try a failed upgrade again. An unknown outcome is only read, never
    // submitted a second time; anything else starts from the installed record
    // as it is now, so a changed generation or candidate is honoured.
    async retry(api, jobID, { current = () => true } = {}) {
      if (!current()) return null
      const op = snapshot.live.find(o => o.jobID === jobID)
      if (!op || op.state !== 'failed') return { ok: false, outcome: 'invalid', message: 'operation_conflict' }
      const held = book.pending(op.addonId)
      if (held && held.unknown) {
        const controller = new AbortController()
        controllers.set(jobID, controller)
        patch(jobID, { state: 'running', cancellable: false, error: '', errorKey: '' })
        const addon = op.addonRecord || { id: op.addonId, generation: Number(held.key.split(':')[2]) || 0 }
        return store.follow(api, { jobID, addon, operationId: held.operationId, key: held.key, controller, submit: false, current, opKind: op.kind, toVersion: op.toVersion })
      }
      // The approval of an approved upgrade is spent when it is accepted: a new
      // try is a new review, never the old approval sent again.
      if (op.kind === 'approval') return { ok: false, outcome: 'review', message: op.errorKey || 'approval_stale' }
      let fresh
      try {
        fresh = (await api.installed()).find(a => a.id === op.addonId)
      } catch (e) {
        return { ok: false, outcome: 'unavailable', message: updateErrorKey(e) }
      }
      if (!current()) return null
      if (!fresh) return { ok: false, outcome: 'invalid', message: 'stale_installed' }
      return store.start(api, fresh, { current })
    },

    // Browser-only operations are scoped to the installation they started
    // against. A replacement or removal retires that observer, even if the
    // replacement has the same version. Never detach an operation in flight.
    reconcileInstalled(installed) {
      for (const op of snapshot.live) {
        if (op.state !== 'failed' || !op.baseGeneration) continue
        const record = installed.find(rec => rec.id === op.addonId)
        if (!record || record.generation > op.baseGeneration) {
          book.resolve(op.addonId, op.key)
          store.dismiss(op.jobID)
        }
      }
    },

    dismiss(jobID) {
      const op = snapshot.live.find(o => o.jobID === jobID)
      if (!op || op.state !== 'failed') return
      settle(jobID, { ...op, outcome: 'failed', state: undefined })
    },

    clearRecords() {
      emit({ ...snapshot, records: [] })
    },

    forAddon(addonId) {
      return snapshot.live.find(op => op.addonId === addonId) || null
    },
  }
  return store
}

export const addonUpgrades = createUpgradeStore()
