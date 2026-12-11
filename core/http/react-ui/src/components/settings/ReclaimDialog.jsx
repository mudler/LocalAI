/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../Dialog'
import { Button, Callout, LoadError, SkeletonRows } from '../ui'
import { storageApi } from '../../utils/api'
import { agoText, bytes, spanText } from '../../utils/storageReclaim'
import { PROTECTED_CODES } from '../../utils/nodeStorage'
import BlockedText from './BlockedText'

function ItemTable({ items, numbered, reasonOf, label }) {
  const { t, i18n } = useTranslation('admin')
  return (
    <table className={`stg-table stg-plan${numbered ? ' stg-plan--numbered' : ''}`} aria-label={label}>
      <thead>
        <tr>
          {numbered && <th className="stg-plan__ord">#</th>}
          <th>{t(reasonOf && items.some(reasonOf) ? 'storage.dialog.itemAndReason' : 'storage.events.item')}</th>
          <th>{t('storage.lastUsed')}</th>
          <th className="dk-num">{t('storage.size')}</th>
        </tr>
      </thead>
      <tbody>
        {items.map((item, i) => (
          <tr key={item.id}>
            {numbered && <td className="stg-plan__ord">{i + 1}</td>}
            <td className="stg-plan__name">
              <span className="stg-name">{item.id}</span>
              {reasonOf?.(item) && <span className="stg-sub">{reasonOf(item)}</span>}
            </td>
            <td className="stg-plan__when">{agoText(item.last_used, i18n.language)}</td>
            <td className="dk-num stg-plan__size">{bytes(item.size_bytes)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

// The list of items left alone, in a disclosure.
function Kept({ items, total, summary, testId, reasonOf }) {
  const { t, i18n } = useTranslation('admin')
  if (!total) return null
  return (
    <details className="stg-kept" open={total <= 5 || undefined} data-testid={testId}>
      <summary>{summary}</summary>
      <ItemTable items={items} label={summary} reasonOf={reasonOf} />
      {total > items.length && <p className="stg-hint">{t('storage.dialog.listed', { shown: items.length, total: total.toLocaleString(i18n.language) })}</p>}
    </details>
  )
}

// What a failed call means. The codes are those of a worker's run.
function errorTitle(error) {
  if (error.code === 'unreachable') return 'storage.dialog.unreachableError'
  if (error.code === 'unknown_outcome') return 'storage.dialog.unknownError'
  if (error.code === 'unsupported') return 'storage.dialog.missingError'
  if (error.status === 403) return 'storage.dialog.forbiddenError'
  if (error.status === 404) return 'storage.dialog.missingError'
  if (error.body?.error?.type === 'storage_reclaim_disabled') return 'storage.dialog.disabledError'
  return 'storage.dialog.error'
}

function Figure({ label, value }) {
  return <div className="stg-sum__fig"><span>{label}</span><strong>{value}</strong></div>
}

// The dry run of one category, and the only way to delete: the destructive
// button at the end of the plan sends dry_run false. Everything before it is a
// dry run.
//
// The Storage tab of a worker passes its own `request` and words (`textId`).
// `block` is why nothing may be deleted as the caller knows it now, which a
// plan made earlier does not: it takes the delete button away.
export default function ReclaimDialog({ category, textId = category.category, request, block, onClose, onRan, onSwitchOn, onChangeLimits }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  const id = category.category
  const onNode = Boolean(request)
  const [state, setState] = useState({ step: 'loading' })
  const live = useRef(true)
  const panel = useRef(null)
  const num = (n) => n.toLocaleString(lang)
  const requestRef = useRef(request)
  requestRef.current = request
  const send = useCallback((dryRun) => (requestRef.current ? requestRef.current(dryRun) : storageApi.reclaim(id, dryRun)), [id])

  const preview = useCallback(() => {
    setState({ step: 'loading' })
    send(true)
      .then(plan => { if (live.current) setState({ step: 'plan', plan }) })
      .catch(error => { if (live.current) setState({ step: 'error', error }) })
  }, [send])

  useEffect(() => {
    live.current = true
    preview()
    return () => { live.current = false }
  }, [preview])

  const run = async () => {
    const plan = state.plan
    setState({ step: 'plan', plan, running: true })
    try {
      const result = await send(false)
      if (live.current) setState({ step: 'done', result })
      onRan()
    } catch (error) {
      // A refusal or a lost answer changes what the caller knows too.
      if (onNode) onRan()
      if (!live.current) return
      const detail = error.body?.error
      if (error.status === 507) setState({ step: 'limit', plan, limit: detail || {} })
      else if (detail?.type === 'storage_reclaim_blocked') setState({ step: 'refused', block: { code: detail.reason, message: detail.message } })
      else setState({ step: 'error', error })
    }
  }

  const { step, plan, result, running } = state

  // The button that was pressed is gone after a step: put the focus on the
  // safe one of the new step, so it stays inside the dialog.
  useEffect(() => {
    if (step !== 'loading') panel.current?.querySelector('[data-autofocus]')?.focus()
  }, [step])
  // A worker that may not delete protects everything, so its plan also falls
  // short of the limits: the block is the cause and goes first.
  const planned = step === 'plan'
  const stopped = planned ? (block && block.code !== 'disabled' ? block : plan.block) : null
  const off = planned && (!plan.enabled || block?.code === 'disabled')
  const blocked = step === 'limit' || (planned && !stopped && !plan.sufficient)
  const empty = planned && !stopped && plan.sufficient && plan.evict_total === 0
  const deletes = planned && !stopped && !blocked && !empty

  const reasonOf = (item) => {
    if (item.reason === 'ttl' && category.limits?.ttl_seconds > 0) {
      return t('storage.reason.ttl', { span: spanText(category.limits.ttl_seconds, lang) })
    }
    return t(`storage.reason.${item.reason}`)
  }
  // Why a protected item is kept, from the plan itself. An older worker gives
  // no reason, and then none is shown.
  const keptReason = (item) => (PROTECTED_CODES.includes(item.protected_reason)
    ? t(`storage.why.${textId}.${item.protected_reason}`, '') : '')

  const limitText = () => {
    if (step !== 'limit') return t('storage.dialog.short.body', { short: bytes(plan.shortfall_bytes) })
    const { limit_kind: kind, limit, shortfall_bytes: short } = state.limit
    return t(`storage.dialog.short.${['max_size', 'min_free', 'disk_total'].includes(kind) ? kind : 'body'}`, { short: bytes(short), limit: bytes(limit) })
  }

  let title = t(`storage.dialog.title.${textId}`)
  let description = t(`storage.dialog.desc.${textId}`)
  if (stopped) {
    description = t('storage.dialog.short.desc')
  } else if (step === 'refused') {
    title = t('storage.dialog.refused.title')
    description = t('storage.dialog.refused.desc')
  } else if (blocked) {
    title = t('storage.dialog.short.title')
    description = t('storage.dialog.short.desc')
  } else if (step === 'done') {
    title = t('storage.dialog.done.title')
    description = t('storage.dialog.done.freed', { size: bytes(result.bytes_freed) })
  }

  const close = (label, autofocus) => <Button onClick={onClose} data-autofocus={autofocus || undefined} disabled={running}>{label}</Button>
  let foot
  if (step === 'done') {
    foot = <Button variant="primary" onClick={onClose} data-autofocus>{t('storage.dialog.done.button')}</Button>
  } else if (blocked) {
    foot = <>{close(t('storage.dialog.close'), true)}<Button variant="primary" onClick={onChangeLimits || onClose}>{t('storage.dialog.changeLimits')}</Button></>
  } else if (off && !stopped) {
    foot = <>{close(t('storage.dialog.close'), true)}{onSwitchOn && <Button variant="primary" onClick={onSwitchOn}>{t('storage.dialog.switchOn')}</Button>}</>
  } else if (deletes) {
    // Cancel holds the focus, so Enter on an opened dialog never deletes.
    foot = (
      <>
        {close(t('storage.dialog.cancel'), true)}
        <Button variant="danger" icon="trash" busy={running} disabled={running} onClick={run} data-testid="storage-confirm">
          {t(`storage.dialog.delete_${textId}`, { count: plan.evict_total, n: num(plan.evict_total) })}
        </Button>
      </>
    )
  } else {
    foot = close(t('storage.dialog.close'), true)
  }

  const after = () => {
    const part = bytes(category.used_bytes - plan.bytes_freed)
    const max = category.limits?.max_size_bytes
    return max > 0 ? t('storage.dialog.of', { part, whole: bytes(max) }) : part
  }

  const summary = deletes && (
    <div className="stg-sum" data-testid="storage-summary">
      <Figure label={t('storage.dialog.frees')} value={bytes(plan.bytes_freed)} />
      {onNode || id === 'models' ? (
        <Figure label={t(onNode ? `storage.dialog.after.${textId}` : 'storage.dialog.modelsAfter')} value={after()} />
      ) : (
        <Figure label={t('storage.dialog.files')} value={t('storage.dialog.of', { part: num(plan.evict_total), whole: num(category.item_count) })} />
      )}
      {category.disk_total_bytes > 0 && <Figure label={t('storage.dialog.freeAfter')} value={bytes(category.disk_free_bytes + plan.bytes_freed)} />}
    </div>
  )

  return (
    <Dialog
      title={title} description={description} foot={foot} onClose={onClose} pending={running}
      closeLabel={t('storage.dialog.close')} testId="storage-dialog" labelId="storage-dialog-title" wide bodyClass="stg-dialog" panelRef={panel}
    >
      {step === 'loading' && <SkeletonRows />}
      {step === 'error' && <LoadError title={t(errorTitle(state.error))} error={state.error} onRetry={preview} />}
      {step === 'refused' && (
        <Callout tone="error" testId="storage-refused"><BlockedText block={state.block} /></Callout>
      )}

      {off && !stopped && !blocked && <Callout tone="info">{t(`storage.dialog.offNote.${textId}`)}</Callout>}
      {stopped && <Callout tone="warn" testId="storage-stopped"><BlockedText block={stopped} /></Callout>}
      {blocked && <Callout tone="error" testId="storage-short">{limitText()} {t(`storage.dialog.short.hint_${textId}`)}</Callout>}
      {empty && <Callout tone="ok" testId="storage-empty">{t('storage.dialog.nothing')}</Callout>}
      {summary}
      {deletes && (
        <>
          <ItemTable items={plan.evict} numbered reasonOf={reasonOf} label={t(`storage.dialog.title.${textId}`)} />
          {plan.evict_total > plan.evict.length && <p className="stg-hint">{t('storage.dialog.listed', { shown: plan.evict.length, total: num(plan.evict_total) })}</p>}
          <p className="stg-hint">{t(`storage.dialog.recheck.${textId}`)}</p>
        </>
      )}
      {(step === 'plan' || step === 'limit') && (
        <Kept
          testId="storage-protected" items={plan.protected} total={plan.protected_total} reasonOf={keptReason}
          summary={t('storage.dialog.protected', { count: plan.protected_total, n: num(plan.protected_total) })}
        />
      )}

      {step === 'done' && (
        <>
          <Callout tone={result.failed?.length ? 'warn' : 'ok'} testId="storage-result">
            {t(`storage.dialog.done.deleted_${textId}`, { count: result.deleted_total, n: num(result.deleted_total) })}
            {result.skipped.length > 0 && ` ${t('storage.dialog.done.skipped', { count: result.skipped.length, n: num(result.skipped.length) })}`}
          </Callout>
          {result.failed?.length > 0 && (
            <Callout tone="error" title={t('storage.dialog.done.failed')}>
              {result.failed.map(line => <span key={line} className="stg-sub dk-mono">{line}</span>)}
            </Callout>
          )}
          {result.deleted.length > 0 && <ItemTable items={result.deleted} numbered reasonOf={reasonOf} label={title} />}
          {result.deleted_total > result.deleted.length && <p className="stg-hint">{t('storage.dialog.listed', { shown: result.deleted.length, total: num(result.deleted_total) })}</p>}
          <Kept
            testId="storage-skipped" items={result.skipped} total={result.skipped.length}
            summary={t('storage.dialog.skipped', { count: result.skipped.length, n: num(result.skipped.length) })}
          />
        </>
      )}
    </Dialog>
  )
}
