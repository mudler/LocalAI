import { useCallback, useMemo } from 'react'
import { useUndoableCancel } from '../../hooks/useUndoableCancel'
import { outsideRun } from '../../utils/changes'

// What runs now, for the Running tab and the Overview: the props of
// RunningList, from the update run (useUpgradeRun) and the operations
// (useActivityFeed). `count` is how many rows the list has.
export function useRunning({ upgrade, feed, rows, userNames }) {
  const run = upgrade.running ? upgrade.run : null
  const operations = useMemo(() => outsideRun(feed.operations.filter(op => !op.error), run), [feed.operations, run])
  const undo = useUndoableCancel({ operations: feed.operations, cancel: feed.cancelOperation })
  const names = useMemo(() => new Map((rows || []).map(r => [r.id, r.name])), [rows])
  const nameOf = useCallback(item => item.title || names.get(item.key) || item.name, [names])
  const who = !run ? null : run.source === 'auto' ? { kind: 'auto' } : { kind: 'person', name: userNames.get(run.actor) || '' }
  return {
    count: (run ? 1 : 0) + operations.length,
    undo,
    list: {
      run, operations, nameOf, who, busy: upgrade.busy, onCancelRun: upgrade.cancel, onCancelItem: upgrade.cancelItem,
      cancelling: undo.waitingFor, onCancel: undo.request, onPause: feed.pauseOperation,
    },
  }
}
