/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import Icon from '../Icon'
import OperationCard from '../OperationCard'
import RunItemRow from '../updates/RunItemRow'
import Who from './Who'
import { useWhen } from '../../hooks/useWhen'
import { cssVars } from '../../utils/modelLedger'
import { busyCount, countsOf, isBusy, runProgress } from '../../utils/upgradeRun'
import '../updates/updates.css'
import '../../pages/operate.css'
import './changes.css'

// What runs now: the update run with its items, then the single operations that
// are not items of it. The Running tab and the Overview draw the same list; on
// the Overview the items start closed.
//
//   run         the running update run, or null
//   operations  the live operations outside the run, and the paused installs
//   nameOf(item)  the name the lists use for an item of the run
//   who         who started the run, as Who takes it
export default function RunningList({ run, operations, nameOf, who, busy, startOpen = false, onCancelRun, onCancelItem, cancelling, onCancel, onPause, onResume, installRequest }) {
  return (
    <ul className="uc-list cg-list" data-testid="changes-running">
      {run && <RunRow run={run} nameOf={nameOf} who={who} busy={busy} startOpen={startOpen} onCancelRun={onCancelRun} onCancelItem={onCancelItem} />}
      {operations.map(op => (
        <li key={op.jobID || op.id} className="cg-op">
          <OperationCard operation={op} cancelling={cancelling?.jobID === op.jobID} onCancel={onCancel} onPause={onPause} onResume={onResume} installRequest={installRequest} />
        </li>
      ))}
    </ul>
  )
}

function RunRow({ run, nameOf, who, busy, startOpen, onCancelRun, onCancelItem }) {
  const { t } = useTranslation('updates')
  const { t: tc } = useTranslation('changes')
  const when = useWhen()
  const [open, setOpen] = useState(startOpen)
  const items = (run.items || []).map(i => ({ ...i, displayName: nameOf(i) }))
  const counts = countsOf(run)
  const progress = runProgress(run)
  // A busy item runs, or the server checks it; an unconfirmed item that no
  // check could answer needs a look.
  const running = busyCount(run)
  const attention = counts.failed + counts.rolled_back + items.filter(i => i.phase === 'unconfirmed' && !isBusy(i)).length
  const parts = [
    counts.updated && t('run.count.updated', { count: counts.updated }),
    running && t('run.count.running', { count: running }),
    counts.queued && t('run.count.waiting', { count: counts.queued }),
    attention && t('run.count.attention', { count: attention }),
  ].filter(Boolean).join(', ')
  const now = items.filter(isBusy).map(i => i.displayName).join(', ')
  const started = run.created_at ? when(run.created_at, Date.now()) : ''
  const title = t('run.title', { count: counts.total })
  return (
    <>
      <li className="uc-row cg-run" data-state="updating" data-testid="updates-run" data-run={run.id}>
        <span className="uc-row__tile" data-tone="accent"><Icon name="arrow-up" aria-hidden="true" /></span>
        <div className="uc-row__main">
          <strong className="uc-row__title">{title}</strong>
          <div className="uc-row__meta">
            <Who who={who} />
            <span data-testid="updates-breakdown">{parts}</span>
            {now && !open && <span>{tc('running.now', { names: now })}</span>}
            {started && <span>{t('run.started', { when: started })}</span>}
          </div>
          <span
            className="dk-progress uc-row__bar" role="progressbar" aria-label={t('run.progress')}
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress} data-testid="updates-run-progress"
          >
            <span className="dk-progress-bar" style={cssVars({ '--dk-value': `${progress}%` })} />
          </span>
        </div>
        <div className="uc-row__acts">
          <span className="cg-pct" aria-hidden="true">{progress}%</span>
          <Button size="sm" variant="ghost" busy={busy === 'cancel'} disabled={Boolean(busy)} onClick={onCancelRun} data-testid="updates-cancel-run">{t('run.cancelRemaining')}</Button>
          <Button
            size="sm" variant="ghost" icon={open ? 'chevron-up' : 'chevron-down'} aria-expanded={open}
            aria-label={`${open ? tc('items.hide') : tc('items.show')}: ${title}`} onClick={() => setOpen(v => !v)} data-testid="updates-run-toggle"
          />
        </div>
      </li>
      {open && items.map(item => (
        <RunItemRow key={item.key} item={item} items={items} runActive busy={busy} onCancel={onCancelItem} />
      ))}
    </>
  )
}
