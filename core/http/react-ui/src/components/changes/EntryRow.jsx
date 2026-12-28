/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, StatusChip } from '../ui'
import Icon from '../Icon'
import RunItemRow, { failureText } from '../updates/RunItemRow'
import { upgradeFailureWords } from '../addons/updateReview'
import Who from './Who'
import { countWords, entryTitle, OUTCOME_LOOK, useTimeWords } from './words'
import { countOutcomes, worstOutcome } from '../../utils/changes'
import { rollbackOf } from '../../utils/previousVersions'

const KIND_ICON = { backend: 'server', model: 'brain', addon: 'puzzle' }
// The chip of one change says how it ended, the chip of a run how many ended
// which way.
function EntryChip({ items }) {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const worst = worstOutcome(items)
  const counts = countOutcomes(items)
  let label
  if (items.length > 1) label = counts.done === items.length ? t('outcome.allDone') : countWords(counts, t)
  else label = worst === 'done' ? t('outcome.done') : tu(`run.phase.${worst}`)
  const { tone, icon } = OUTCOME_LOOK[worst]
  return <StatusChip tone={tone} icon={icon} label={label} testId="change-outcome" />
}

// Why a change did not end as asked, and what replaced it since.
function useDetail(item) {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const { t: ta } = useTranslation('addons')
  if (item.resolved) return { text: t('history.resolved') }
  if (!item.problem) return null
  const { source } = item
  if (source.phase === 'skipped') return { tone: 'warn', text: tu('run.detail.skippedWhy', { reason: upgradeFailureWords(source.error_key, ta, source.error || source.message, 'run').replace(/[.\s]+$/, '') }) }
  if (source.phase) return { tone: item.outcome === 'failed' ? 'error' : 'warn', text: failureText(source, item.name, tu, ta) }
  if (source.errorKey === 'interrupted') return { tone: 'error', text: t('history.interrupted') }
  return source.error ? { tone: item.outcome === 'failed' ? 'error' : 'warn', text: source.error } : null
}

// One change of the history: a single install, removal or update, or an update
// run of several items that opens to show them.
//
//   named     the address names this run: it opens and scrolls into view
//   onRetry(entry)  runs again what did not work; pending while it is asked
//   rollbacks       the kept versions by the job that replaced them: only what
//                   the server can go back to now (rollbacksByChange)
//   onRollBack(kept)  asks to go back to one
export default function EntryRow({ entry, named = false, pending = false, locked = false, onRetry, rollbacks, onRollBack }) {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const { t: to } = useTranslation('operate')
  const words = useTimeWords()
  const [open, setOpen] = useState(named)
  const row = useRef(null)
  useEffect(() => {
    if (!named) return
    setOpen(true)
    row.current?.scrollIntoView?.({ block: 'nearest' })
  }, [named])
  const { items } = entry
  const many = items.length > 1
  const item = items[0]
  const worst = worstOutcome(items)
  const single = useDetail(item)
  const detail = many ? null : single
  const icon = many ? 'arrow-up' : item.outcome === 'cancelled' ? 'close' : item.action === 'remove' ? 'trash' : item.action === 'rollback' ? 'history' : KIND_ICON[item.kind]
  const title = entryTitle(entry, t)
  const kept = many ? null : rollbackOf(item, rollbacks)
  const canRetry = items.some(i => i.retryable)
  const cancelled = !many && item.outcome === 'cancelled'
  const retryLabel = many ? tu('run.retryFailed') : cancelled ? to('activity.startAgain') : tu('row.retry')
  return (
    <>
      <li ref={row} className="uc-row cg-entry" data-testid="change-entry" data-id={entry.id} data-outcome={worst} data-named={named || undefined}>
        <span className="uc-row__tile" data-tone={OUTCOME_LOOK[worst].tile}><Icon name={icon} aria-hidden="true" /></span>
        <div className="uc-row__main">
          <div className="uc-row__name">
            <strong className="uc-row__title">{title}</strong>
            {!many && <span className="uc-row__tag">{t(`kindTag.${item.kind}`)}</span>}
          </div>
          <div className="uc-row__meta">
            <time dateTime={entry.at}>{words.time(entry.at)}</time>
            <Who who={entry.who} />
            {many && <span>{items.map(i => i.name).join(', ')}</span>}
            {!many && (item.from || item.to) && (
              <span className="uc-row__versions" data-testid="change-versions">
                {item.from && item.to ? tu('row.versions', { from: item.from, to: item.to }) : t('history.version', { version: item.to || item.from })}
              </span>
            )}
            {!many && item.nodes > 1 && <span>{tu('row.nodes', { count: item.nodes })}</span>}
            {entry.seconds > 0 && <span>{t('history.took', { duration: words.duration(entry.seconds) })}</span>}
          </div>
          {detail && <p className="uc-row__detail" data-tone={detail.tone}>{detail.text}</p>}
          {!many && (item.source.warnings || []).map(line => <p key={line} className="uc-row__detail" data-tone="warn" data-testid="change-warning">{line}</p>)}
        </div>
        <div className="uc-row__chip"><EntryChip items={items} /></div>
        <div className="uc-row__acts">
          {canRetry && (
            <Button
              size="sm" icon="refresh" busy={pending} disabled={pending || (locked && entry.type === 'run')}
              title={locked && entry.type === 'run' ? tu('run.busy') : cancelled ? to('activity.startAgainTitle') : undefined}
              onClick={() => onRetry(entry)} aria-label={`${retryLabel}: ${many ? title : item.name}`} data-testid="change-retry"
            >
              {retryLabel}
            </Button>
          )}
          {kept && <RollBackButton kept={kept} locked={locked} onRollBack={onRollBack} />}
          {many && (
            <Button
              size="sm" variant="ghost" icon={open ? 'chevron-up' : 'chevron-down'} aria-expanded={open}
              aria-label={`${open ? t('items.hide') : t('items.show')}: ${title}`} onClick={() => setOpen(v => !v)} data-testid="change-toggle"
            />
          )}
        </div>
      </li>
      {many && open && items.map(i => (
        <RunItemRow key={i.key} item={{ ...i.source, displayName: i.name }} items={[]} note={i.resolved ? t('history.resolved') : ''} rollBack={rollbackOf(i, rollbacks) ? <RollBackButton kept={rollbackOf(i, rollbacks)} locked={locked} onRollBack={onRollBack} /> : null} />
      ))}
    </>
  )
}

// Offered only for a version the server says it can go back to. While an
// update run runs the server refuses it, so the button waits.
function RollBackButton({ kept, locked, onRollBack }) {
  const { t } = useTranslation('changes')
  const label = t(kept.newer ? 'rollback.undo' : 'rollback.action')
  return (
    <Button size="sm" icon="history" disabled={locked} title={locked ? t('rollback.runActive') : undefined} onClick={() => onRollBack(kept)} aria-label={`${label}: ${kept.name}`} data-testid="change-rollback">
      {label}
    </Button>
  )
}
