import { useCallback, useMemo } from 'react'
import { useResume } from '../../hooks/useResume'
import { useUndoableCancel } from '../../hooks/useUndoableCancel'
import { outsideRun, whoOfRun } from '../../utils/changes'

// What runs now, for the Running tab and the Overview: the props of
// RunningList, from the update run (useUpgradeRun) and the operations
// (useActivityFeed). `count` is how many rows the list has and `live` how
// many of them run: the paused installs come last and wait for a person.
export function useRunning({ upgrade, feed, rows, userNames, addToast }) {
  const run = upgrade.running ? upgrade.run : null
  const { paused } = feed
  const operations = useMemo(() => [...outsideRun(feed.operations.filter(op => !op.error), run), ...paused], [feed.operations, paused, run])
  const listed = useMemo(() => [...feed.operations, ...paused], [feed.operations, paused])
  const undo = useUndoableCancel({ operations: listed, cancel: feed.cancelOperation })
  const resume = useResume(feed.resumeOperation, addToast)
  const names = useMemo(() => new Map((rows || []).map(r => [r.id, r.name])), [rows])
  const nameOf = useCallback(item => item.title || names.get(item.key) || item.name, [names])
  const who = run ? whoOfRun(run, userNames) : null
  return {
    count: (run ? 1 : 0) + operations.length,
    live: (run ? 1 : 0) + operations.length - paused.length,
    undo,
    list: {
      run, operations, nameOf, who, busy: upgrade.busy, onCancelRun: upgrade.cancel, onCancelItem: upgrade.cancelItem,
      cancelling: undo.waitingFor, onCancel: undo.request, onPause: feed.pauseOperation, onResume: resume.request, resuming: resume.pending,
    },
  }
}
