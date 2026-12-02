import { useCallback, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { modelsApi } from '../utils/api'
import { adoptBody, adoptOutcome, adoptSummary, canAdopt, mapLimit } from '../utils/modelUpdates'
import { useOperations } from './useOperations'

// What the Updates page and the Models page do to a model row: open the
// upgrade confirmation, start the upgrade it confirms, retry a failed one,
// cancel one that has not stopped the model yet, remove the old version an
// upgrade kept (after a confirmation) and set or release the hold. Each is a
// click; the read model is read again after each, so the row shows the new
// state at once.
//
// Adopt records where a model installed by an earlier release came from. It
// runs no check, so the hook runs one after it. With one gallery that lists the
// entry it just works; with several the server answers 409 with the
// candidates and the hook opens the inline picker (ModelAdoptPicker) with them
// filled in. A failed adoption stays in `failures` until it succeeds, so the
// row keeps a "Retry adopt" and the picker. "Adopt all" runs every adoptable
// model with a few calls at once and says how many were adopted, need a
// choice or failed, without stopping at the first failure. "Dismiss" leaves a
// model untracked on the server; "Restore" tracks it again.
//
// `readModels` is the UpdatesContext reader. `addToast` (optional) shows the
// outcome of an adoption. `onStarted` (optional) is called after an upgrade
// or a retry was accepted: the server may have started a run of one for it.
export function useModelUpgradeActions({ readModels, addToast, onStarted }) {
  const { t } = useTranslation('updates')
  const startedRef = useRef(onStarted)
  startedRef.current = onStarted
  const started = useCallback(() => { if (startedRef.current) startedRef.current() }, [])
  const { cancelOperation, refetch: refetchOperations } = useOperations()
  const [confirming, setConfirming] = useState(null)
  const [removing, setRemoving] = useState(null)
  // The model whose inline picker is open, and why adopting it failed, by name:
  // { kind: 'input' | 'failed', message, candidates }.
  const [pickerName, setPickerName] = useState('')
  const [failures, setFailures] = useState({})
  // The last "Adopt all": { adopted, input, failed } lists of { name, message }.
  const [summary, setSummary] = useState(null)
  const [bulkBusy, setBulkBusy] = useState(false)
  const [pendingNames, setPendingNames] = useState(() => new Set())
  const [announcement, setAnnouncement] = useState('')

  const mark = useCallback((name, on) => setPendingNames((prev) => {
    const next = new Set(prev)
    if (on) next.add(name)
    else next.delete(name)
    return next
  }), [])

  const after = useCallback(async () => {
    await Promise.allSettled([readModels ? readModels() : null, refetchOperations ? refetchOperations() : null])
  }, [readModels, refetchOperations])

  // Runs one call for a row, with its pending mark and its words.
  const run = useCallback(async (row, call, okWords) => {
    mark(row.name, true)
    try {
      const out = await call()
      if (okWords) setAnnouncement(okWords(out))
      return out
    } catch (e) {
      setAnnouncement(t('model.live.failed', { name: row.name, message: (e && e.message) || t('row.noReason') }))
      return null
    } finally {
      mark(row.name, false)
      await after()
    }
  }, [after, mark, t])

  const upgrade = useCallback((row) => setConfirming(row), [])

  // The dialog's confirm. It throws so the dialog can show a refusal (a 409
  // that names keys that still need a choice).
  const start = useCallback(async (row, body) => {
    mark(row.name, true)
    try {
      await modelsApi.upgrade(row.name, body)
      setAnnouncement(t('model.live.started', { name: row.name }))
      started()
    } finally {
      mark(row.name, false)
      await after()
    }
  }, [after, mark, started, t])

  const retry = useCallback((row) => run(row, async () => {
    const out = await modelsApi.retryUpgrade(row.name)
    started()
    return out
  }, () => t('model.live.started', { name: row.name })), [run, started, t])

  const cancel = useCallback((row) => { if (row.jobID) cancelOperation(row.jobID) }, [cancelOperation])

  const removeOld = useCallback((row) => setRemoving(row), [])
  const confirmRemoveOld = useCallback(async () => {
    const row = removing
    if (!row) return
    await run(row, () => modelsApi.removeOld(row.name), (out) => t('model.live.removed', { name: row.name, count: out && Array.isArray(out.removed) ? out.removed.length : 0 }))
    setRemoving(null)
  }, [removing, run, t])

  const setHold = useCallback((row, hold) => run(
    row,
    () => modelsApi.setHold(row.name, hold),
    () => (hold ? t('model.live.held', { name: row.name }) : t('model.live.released', { name: row.name })),
  ), [run, t])

  const say = useCallback((message, type) => {
    setAnnouncement(message)
    if (addToast) addToast(message, type, undefined, { testId: 'model-adopt-toast' })
  }, [addToast])

  // Sends the adoption, then checks the model gallery and reads it again: the
  // adoption itself says nothing about updates. Throws what the API threw; a
  // failed check after a good adoption is said, not thrown.
  const adoptNow = useCallback(async (row, pick) => {
    mark(row.name, true)
    try {
      const out = await modelsApi.adopt(row.name, adoptBody(pick))
      const gallery = (out && out.gallery) || (pick && pick.gallery) || row.gallery || ''
      try {
        await modelsApi.checkUpdatesNow()
        say(t(out && out.filesMatch === false ? 'model.live.adoptedDiffers' : 'model.live.adopted', { name: row.name, gallery }), 'success')
      } catch (e) {
        say(t('model.live.adoptedNoCheck', { name: row.name, message: (e && e.message) || t('row.noReason') }), 'warning')
      }
      return out
    } finally {
      mark(row.name, false)
      await after()
    }
  }, [after, mark, say, t])

  const setFailure = useCallback((name, failure) => setFailures((prev) => {
    const next = { ...prev }
    if (failure) next[name] = failure
    else delete next[name]
    return next
  }), [])

  // The Adopt and Retry adopt button: the server picks the entry when exactly
  // one gallery lists it. A refusal that a choice settles opens the picker
  // with the candidates; any other refusal is said and kept on the row.
  const adopt = useCallback(async (row) => {
    try {
      await adoptNow(row, null)
      setFailure(row.name, null)
    } catch (e) {
      const out = adoptOutcome(e)
      setFailure(row.name, out)
      if (out.kind === 'input') setPickerName(row.name)
      else say(t('model.live.adoptFailed', { name: row.name, message: out.message || t('row.noReason') }), 'error')
    }
  }, [adoptNow, say, setFailure, t])

  // The picker's confirm. It throws so the picker can show the refusal.
  const confirmAdopt = useCallback(async (row, pick) => {
    try {
      await adoptNow(row, pick)
    } catch (e) {
      setFailure(row.name, adoptOutcome(e))
      throw e
    }
    setFailure(row.name, null)
    setPickerName('')
  }, [adoptNow, setFailure])

  // Adopts every model of rows that can be, three at a time. One that fails
  // does not stop the others. One check after the last adoption, not one per
  // model.
  const adoptAll = useCallback(async (rows) => {
    const todo = (rows || []).filter(canAdopt)
    if (todo.length === 0 || bulkBusy) return null
    setBulkBusy(true)
    setSummary(null)
    try {
      const results = await mapLimit(todo, 3, async (row) => {
        mark(row.name, true)
        try {
          await modelsApi.adopt(row.name, {})
          return { kind: 'adopted', name: row.name }
        } catch (e) {
          const out = adoptOutcome(e)
          return { ...out, name: row.name }
        } finally {
          mark(row.name, false)
        }
      })
      const sum = adoptSummary(results)
      setFailures((prev) => {
        const next = { ...prev }
        for (const r of sum.adopted) delete next[r.name]
        for (const r of [...sum.input, ...sum.failed]) next[r.name] = { kind: r.kind, message: r.message, candidates: r.candidates }
        return next
      })
      if (sum.adopted.length > 0) {
        try { await modelsApi.checkUpdatesNow() } catch { /* the next poll reads the state */ }
      }
      setSummary(sum)
      say(t('model.bulk.done', { adopted: sum.adopted.length, input: sum.input.length, failed: sum.failed.length }), sum.failed.length > 0 ? 'warning' : 'success')
      return sum
    } finally {
      setBulkBusy(false)
      await after()
    }
  }, [after, bulkBusy, mark, say, t])

  // Runs "Adopt all" again on what failed or needed input last time.
  const retryLeftovers = useCallback((rows) => adoptAll((rows || []).filter(r => failures[r.name])), [adoptAll, failures])

  // Leaves the models untracked (dismissed true) or tracks them again. The
  // server keeps the list, so every browser sees the same one.
  const setDismissed = useCallback(async (rows, dismissed) => {
    const names = (rows || []).map(r => r.name)
    if (names.length === 0) return null
    names.forEach(n => mark(n, true))
    try {
      const out = await modelsApi.dismiss(names, dismissed)
      const count = out && Array.isArray(out.changed) ? out.changed.length : 0
      if (dismissed) names.forEach(n => setFailure(n, null))
      say(t(dismissed ? 'model.dismiss.done' : 'model.dismiss.restored', { count, name: names[0] }), 'success')
      setSummary(null)
      return out
    } catch (e) {
      say(t('model.dismiss.failed', { message: (e && e.message) || t('row.noReason') }), 'error')
      return null
    } finally {
      names.forEach(n => mark(n, false))
      await after()
    }
  }, [after, mark, say, setFailure, t])
  const dismiss = useCallback((rows) => setDismissed(Array.isArray(rows) ? rows : [rows], true), [setDismissed])
  const restore = useCallback((rows) => setDismissed(Array.isArray(rows) ? rows : [rows], false), [setDismissed])

  const pending = useCallback((row) => pendingNames.has(row.name), [pendingNames])

  return {
    actions: {
      upgrade, retry, cancel, removeOld, setHold, adopt, pending, dismiss, restore,
      choose: (row) => setPickerName(row.name),
      pickerOpen: (row) => pickerName === row.name,
      closePicker: () => setPickerName(''),
      confirmAdopt,
      failure: (row) => failures[row.name] || null,
    },
    confirming,
    closeConfirm: () => setConfirming(null),
    start,
    removing,
    removingPending: removing ? pendingNames.has(removing.name) : false,
    closeRemove: () => setRemoving(null),
    confirmRemoveOld,
    picker: pickerName,
    closePicker: () => setPickerName(''),
    confirmAdopt,
    adoptAll,
    retryLeftovers,
    dismissAll: dismiss,
    restoreAll: restore,
    summary,
    clearSummary: () => setSummary(null),
    bulkBusy,
    failures,
    announcement,
  }
}
