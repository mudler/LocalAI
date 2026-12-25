/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { promptCacheApi } from '../../utils/api'
import { formatBytes } from '../../utils/format'
import { reclaimErrorMessage, reclaimPlanLines, reclaimPlanOutcome } from '../../utils/promptCache'
import ConfirmDialog from '../ConfirmDialog'

// "Free space now", shared by the banner of the settings page and the actions
// of an inbox item: a dry run first, then a confirmation that lists what would
// be deleted, then the real run. Nothing is deleted before the person confirms.
//
//   const flow = useReclaimFlow({ notify, onDone })
//   <Button onClick={flow.start} disabled={flow.planning}>...</Button>
//   {flow.dialog}
//
// notify(message, type) shows the outcome ('success', 'info' or 'error').
// onDone runs after a real run, so the caller can read its numbers again.
export function useReclaimFlow({ notify, onDone }) {
  const [plan, setPlan] = useState(null)
  const [planning, setPlanning] = useState(false)
  const [reclaiming, setReclaiming] = useState(false)

  const start = async () => {
    setPlanning(true)
    try {
      const report = await promptCacheApi.reclaim(true)
      if (!report.items?.length) {
        notify?.('LocalAI has nothing of its own to free here. Free disk space on the node, or lower "Low free space" in the settings.', 'info')
      } else {
        setPlan(report)
      }
    } catch (err) {
      notify?.(reclaimErrorMessage(err), 'error')
    } finally {
      setPlanning(false)
    }
  }

  const run = async () => {
    setReclaiming(true)
    try {
      const report = await promptCacheApi.reclaim(false)
      const done = (report.items || []).filter(i => i.deleted)
      notify?.(`Freed ${formatBytes(report.freed || 0)} in ${done.length} ${done.length === 1 ? 'file' : 'files'}.`, 'success')
      onDone?.(report)
    } catch (err) {
      notify?.(reclaimErrorMessage(err), 'error')
    } finally {
      setReclaiming(false)
      setPlan(null)
    }
  }

  const dialog = (
    <ConfirmDialog
      open={!!plan}
      danger
      title="Free space now?"
      message={plan && <ReclaimPlan report={plan} />}
      confirmLabel="Delete and free space"
      pendingLabel="Freeing space"
      pending={reclaiming}
      onConfirm={run}
      onCancel={() => setPlan(null)}
    />
  )
  return { start, planning, dialog }
}

// What a dry run would delete, by tier, for the confirmation.
export function ReclaimPlan({ report }) {
  const lines = reclaimPlanLines(report)
  return (
    <div data-testid="prompt-cache-reclaim-plan">
      <p>LocalAI deletes only its own files, from the cheapest to lose to the dearest, and stops once the disk is above the low mark. It never deletes a model you installed. This is what it would delete:</p>
      <ul>
        {lines.map(l => (
          <li key={l.id} data-testid={`prompt-cache-reclaim-${l.id}`}>
            <strong>{l.label}</strong>: {l.files} {l.files === 1 ? 'item' : 'items'}, {formatBytes(l.bytes)}
            {l.names.length > 0 && <> ({l.names.join(', ')}{l.files > l.names.length ? ', ...' : ''})</>}
          </li>
        ))}
      </ul>
      <p>{reclaimPlanOutcome(report)}</p>
    </div>
  )
}
