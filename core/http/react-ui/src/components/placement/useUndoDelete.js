import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { nodesApi } from '../../utils/api'

export const UNDO_MS = 6000

// Deleting a rule waits a few seconds so it can be taken back. The server has no
// hold on a delete, so the wait is in the browser: the row goes at once, the
// call runs when the time ends, Undo makes it stay. Asking for a second delete,
// or leaving the page, finishes the first.
//
//   pending     the rule waiting to be deleted, or null
//   askDelete   start the wait for a rule
//   undo        cancel it
//   expire      finish it now (the toast's timer and its Dismiss button)
export default function useUndoDelete({ addToast, refresh }) {
  const { t } = useTranslation('swarm')
  const [pending, setPending] = useState(null)
  const current = useRef(null)
  current.current = pending

  const commit = useCallback(async entry => {
    if (!entry) return
    try {
      await nodesApi.deleteScheduling(entry.model_name)
      addToast?.(t('rules.removed'), 'success')
    } catch (err) {
      addToast?.(t('rules.removeFailed', { message: err.message }), 'error')
    } finally {
      refresh()
    }
  }, [addToast, refresh, t])

  const askDelete = useCallback(rule => {
    if (current.current) void commit(current.current)
    setPending(rule)
  }, [commit])
  const expire = useCallback(() => { const entry = current.current; setPending(null); void commit(entry) }, [commit])
  const undo = useCallback(() => setPending(null), [])

  const commitRef = useRef(commit)
  commitRef.current = commit
  useEffect(() => () => { if (current.current) void commitRef.current(current.current) }, [])

  return { pending, askDelete, undo, expire }
}
