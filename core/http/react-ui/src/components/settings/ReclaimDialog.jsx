/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../Dialog'
import { Button, Callout, LoadError, SkeletonRows } from '../ui'
import { storageApi } from '../../utils/api'
import { agoText, bytes, spanText } from '../../utils/storageReclaim'

function ItemTable({ items, numbered, reasonOf, label }) {
  const { t, i18n } = useTranslation('admin')
  return (
    <table className={`stg-table stg-plan${numbered ? ' stg-plan--numbered' : ''}`} aria-label={label}>
      <thead>
        <tr>
          {numbered && <th className="stg-plan__ord">#</th>}
          <th>{t(reasonOf ? 'storage.dialog.itemAndReason' : 'storage.events.item')}</th>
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
              {reasonOf && <span className="stg-sub">{reasonOf(item)}</span>}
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
function Kept({ items, total, summary, testId }) {
  const { t, i18n } = useTranslation('admin')
  if (!total) return null
  return (
    <details className="stg-kept" open={total <= 5 || undefined} data-testid={testId}>
      <summary>{summary}</summary>
      <ItemTable items={items} label={summary} />
      {total > items.length && <p className="stg-hint">{t('storage.dialog.listed', { shown: items.length, total: total.toLocaleString(i18n.language) })}</p>}
    </details>
  )
}

function Figure({ label, value }) {
  return <div className="stg-sum__fig"><span>{label}</span><strong>{value}</strong></div>
}

// The dry run of one category, and the only way to delete: the destructive
// button at the end of the plan sends dry_run false. Everything before it is a
// dry run.
export default function ReclaimDialog({ category, onClose, onRan, onSwitchOn }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  const id = category.category
  const [state, setState] = useState({ step: 'loading' })
  const live = useRef(true)
  const panel = useRef(null)
  const num = (n) => n.toLocaleString(lang)

  const preview = useCallback(() => {
    setState({ step: 'loading' })
    storageApi.reclaim(id, true)
      .then(plan => { if (live.current) setState({ step: 'plan', plan }) })
      .catch(error => { if (live.current) setState({ step: 'error', error }) })
  }, [id])

  useEffect(() => {
    live.current = true
    preview()
    return () => { live.current = false }
  }, [preview])

  const run = async () => {
    const plan = state.plan
    setState({ step: 'plan', plan, running: true })
    try {
      const result = await storageApi.reclaim(id, false)
      if (live.current) setState({ step: 'done', result })
      onRan()
    } catch (error) {
      if (!live.current) return
      if (error.status === 507) setState({ step: 'limit', plan, limit: error.body?.error || {} })
      else setState({ step: 'error', error })
    }
  }

  const { step, plan, result, running } = state

  // The button that was pressed is gone after a step: put the focus on the
  // safe one of the new step, so it stays inside the dialog.
  useEffect(() => {
    if (step !== 'loading') panel.current?.querySelector('[data-autofocus]')?.focus()
  }, [step])
  const blocked = step === 'limit' || (step === 'plan' && !plan.sufficient)
  const empty = step === 'plan' && plan.sufficient && plan.evict_total === 0

  const reasonOf = (item) => {
    if (item.reason === 'ttl' && category.limits?.ttl_seconds > 0) {
      return t('storage.reason.ttl', { span: spanText(category.limits.ttl_seconds, lang) })
    }
    return t(`storage.reason.${item.reason}`)
  }

  const limitText = () => {
    if (step !== 'limit') return t('storage.dialog.short.body', { short: bytes(plan.shortfall_bytes) })
    const { limit_kind: kind, limit, shortfall_bytes: short } = state.limit
    return t(`storage.dialog.short.${['max_size', 'min_free', 'disk_total'].includes(kind) ? kind : 'body'}`, { short: bytes(short), limit: bytes(limit) })
  }

  let title = t(`storage.dialog.title.${id}`)
  let description = t(`storage.dialog.desc.${id}`)
  if (blocked) {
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
    foot = <>{close(t('storage.dialog.close'), true)}<Button variant="primary" onClick={onClose}>{t('storage.dialog.changeLimits')}</Button></>
  } else if (step === 'plan' && !plan.enabled) {
    foot = <>{close(t('storage.dialog.close'), true)}<Button variant="primary" onClick={onSwitchOn}>{t('storage.dialog.switchOn')}</Button></>
  } else if (step === 'plan' && !empty) {
    // Cancel holds the focus, so Enter on an opened dialog never deletes.
    foot = (
      <>
        {close(t('storage.dialog.cancel'), true)}
        <Button variant="danger" icon="trash" busy={running} disabled={running} onClick={run} data-testid="storage-confirm">
          {t(`storage.dialog.delete_${id}`, { count: plan.evict_total, n: num(plan.evict_total) })}
        </Button>
      </>
    )
  } else {
    foot = close(t('storage.dialog.close'), true)
  }

  const summary = step === 'plan' && !blocked && !empty && (
    <div className="stg-sum" data-testid="storage-summary">
      <Figure label={t('storage.dialog.frees')} value={bytes(plan.bytes_freed)} />
      {id === 'models' ? (
        <Figure
          label={t('storage.dialog.modelsAfter')}
          value={category.limits?.max_size_bytes > 0
            ? t('storage.dialog.of', { part: bytes(category.used_bytes - plan.bytes_freed), whole: bytes(category.limits.max_size_bytes) })
            : bytes(category.used_bytes - plan.bytes_freed)}
        />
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
      {step === 'error' && (
        <LoadError
          title={t(state.error.status === 409 ? 'storage.dialog.disabledError' : state.error.status === 404 ? 'storage.dialog.missingError' : 'storage.dialog.error')}
          error={state.error} onRetry={preview}
        />
      )}

      {step === 'plan' && !plan.enabled && !blocked && <Callout tone="info">{t(`storage.dialog.offNote.${id}`)}</Callout>}
      {blocked && <Callout tone="error" testId="storage-short">{limitText()} {t(`storage.dialog.short.hint_${id}`)}</Callout>}
      {empty && <Callout tone="ok" testId="storage-empty">{t('storage.dialog.nothing')}</Callout>}
      {summary}
      {step === 'plan' && !blocked && !empty && (
        <>
          <ItemTable items={plan.evict} numbered reasonOf={reasonOf} label={t(`storage.dialog.title.${id}`)} />
          {plan.evict_total > plan.evict.length && <p className="stg-hint">{t('storage.dialog.listed', { shown: plan.evict.length, total: num(plan.evict_total) })}</p>}
          <p className="stg-hint">{t(`storage.dialog.recheck.${id}`)}</p>
        </>
      )}
      {(step === 'plan' || step === 'limit') && (
        <Kept
          testId="storage-protected" items={plan.protected} total={plan.protected_total}
          summary={t('storage.dialog.protected', { count: plan.protected_total, n: num(plan.protected_total) })}
        />
      )}

      {step === 'done' && (
        <>
          <Callout tone={result.failed?.length ? 'warn' : 'ok'} testId="storage-result">
            {t(`storage.dialog.done.deleted_${id}`, { count: result.deleted_total, n: num(result.deleted_total) })}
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
