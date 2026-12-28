/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ConfirmDialog from '../ConfirmDialog'
import { Button, LoadError, Switch } from '../ui'
import Icon from '../Icon'
import { previousVersionsApi, settingsApi } from '../../utils/api'
import { shortVersion } from '../../utils/changes'
import { formatBytes } from '../../utils/format'
import { reasonKey } from '../../utils/previousVersions'

const KIND_ICON = { backend: 'server', model: 'brain' }

// The previous versions the server keeps for a roll back: the disk space they
// use, each one with why it cannot be used when it cannot, a way to delete one
// or all, and the switch that keeps them.
//
//   previous        usePreviousVersions
//   onRollBack(it)  asks to go back to one
//   runActive       an update run runs, which refuses a roll back
export default function KeptVersions({ previous, onRollBack, runActive, addToast }) {
  const { t } = useTranslation('changes')
  const [open, setOpen] = useState(false)
  const [asked, setAsked] = useState(null)
  const [busy, setBusy] = useState(false)
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  const id = useId()
  const { list, error, refresh } = previous
  if (error) return <LoadError title={t('kept.error')} error={{ message: error }} nothingChanged={false} onRetry={refresh} testId="kept-error" />
  if (!list) return null
  const items = list.items || []

  const run = async (work) => {
    setBusy(true)
    try {
      await work()
    } catch (err) {
      addToast?.(t('kept.failed', { message: err.body?.error || err.message }), 'error')
    } finally {
      await refresh()
      if (alive.current) { setBusy(false); setAsked(null) }
    }
  }
  const remove = () => run(async () => {
    const out = asked === 'all' ? await previousVersionsApi.removeAll() : await previousVersionsApi.remove(asked.kind, asked.name)
    if (out?.error) throw new Error(out.error)
  })
  const keep = on => run(async () => {
    const out = await settingsApi.save({ keep_previous_versions: on })
    if (out && out.success === false) throw new Error(out.error || out.message || '')
  })
  return (
    <section className="cg-kept" aria-labelledby={`${id}-title`} data-testid="kept-versions">
      <div className="cg-kind__head">
        <h2 className="uc-group__title" id={`${id}-title`}>{t('kept.title')} {items.length > 0 && <span className="uc-group__count">{items.length}</span>}</h2>
        <span className="cg-auto">
          <span id={`${id}-keep`}>{t(list.keep ? 'kept.on' : 'kept.off')}</span>
          <Switch checked={list.keep} disabled={busy} onChange={keep} labelledBy={`${id}-keep`} testId="kept-switch" />
        </span>
      </div>
      <div className="cg-line cg-kept__line">
        <span data-testid="kept-total">{items.length > 0 ? t('kept.total', { count: items.length, size: formatBytes(list.total_size || 0) }) : t('kept.none')}</span>
        {items.length > 0 && (
          <>
            <Button size="sm" variant="ghost" icon={open ? 'chevron-up' : 'chevron-down'} aria-expanded={open} onClick={() => setOpen(v => !v)} data-testid="kept-toggle">{t(open ? 'kept.hide' : 'kept.show')}</Button>
            <Button size="sm" variant="ghost" icon="trash" disabled={busy} onClick={() => setAsked('all')} data-testid="kept-delete-all">{t('kept.deleteAll')}</Button>
          </>
        )}
      </div>
      {(list.errors || []).map(line => <p key={line} className="uc-row__detail" data-tone="error">{line}</p>)}
      {open && items.length > 0 && (
        <ul className="uc-list cg-list">
          {items.map((it) => {
            const from = shortVersion(it.current)
            const version = shortVersion(it.version)
            return (
              <li key={`${it.kind}:${it.name}`} className="uc-row" data-testid="kept-row" data-name={it.name} data-available={it.available || undefined}>
                <span className="uc-row__tile"><Icon name={KIND_ICON[it.kind] || 'server'} aria-hidden="true" /></span>
                <div className="uc-row__main">
                  <div className="uc-row__name">
                    <strong className="uc-row__title">{it.name}</strong>
                    <span className="uc-row__tag">{t(`kindTag.${it.kind}`)}</span>
                  </div>
                  <div className="uc-row__meta">
                    {version && <span className="uc-row__versions">{t('history.version', { version })}</span>}
                    {from && <span>{t('kept.installed', { version: from })}</span>}
                    <span>{formatBytes(it.size || 0)}</span>
                  </div>
                  {!it.available && <p className="uc-row__detail" data-tone="muted">{t(`kept.reason.${reasonKey(it.reason)}`)}</p>}
                </div>
                <div className="uc-row__acts">
                  {it.available && (
                    <Button size="sm" icon="history" disabled={busy || runActive} title={runActive ? t('rollback.runActive') : undefined} onClick={() => onRollBack(it)} aria-label={`${t(it.newer ? 'rollback.undo' : 'rollback.action')}: ${it.name}`} data-testid="kept-rollback">
                      {t(it.newer ? 'rollback.undo' : 'rollback.action')}
                    </Button>
                  )}
                  <Button size="sm" variant="ghost" icon="trash" disabled={busy} onClick={() => setAsked(it)} aria-label={t('kept.deleteNamed', { name: it.name })} data-testid="kept-delete">{t('kept.delete')}</Button>
                </div>
              </li>
            )
          })}
        </ul>
      )}
      {asked && (
        <ConfirmDialog
          open danger pending={busy} onConfirm={remove} onCancel={() => setAsked(null)}
          title={asked === 'all' ? t('kept.deleteAllTitle') : t('kept.deleteTitle', { name: asked.name })}
          confirmLabel={t('kept.delete')}
          message={<p>{asked === 'all' ? t('kept.deleteAllBody', { size: formatBytes(list.total_size || 0) }) : t('kept.deleteBody', { size: formatBytes(asked.size || 0), name: asked.name })}</p>}
        />
      )}
    </section>
  )
}
