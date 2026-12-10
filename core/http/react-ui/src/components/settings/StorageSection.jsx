/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, LoadError, SkeletonRows, StatusChip } from '../ui'
import { storageApi } from '../../utils/api'
import { FIELDS } from '../../utils/settingsSchema'
import { agoText, bytes, floorBytes, overLimit, percentOf, spanText } from '../../utils/storageReclaim'
import ReclaimDialog from './ReclaimDialog'
import './storage.css'

// The flags a worker reads at start. A per-worker override through the admin
// API changes them without a restart, but has no page yet.
const WORKER_COMMAND = `local-ai worker --register-to http://frontend:8080 \\
  --reclaim-models-max-size=200GB \\
  --reclaim-staging-enabled --reclaim-staging-ttl=6h`

// The state of GET /api/storage. `version` changes after a save, so the
// figures follow the limits just applied.
function useStorageStatus(version) {
  const [state, setState] = useState({ status: null, error: null })
  const live = useRef(true)
  const load = useCallback(() => storageApi.status()
    .then(status => { if (live.current) setState({ status, error: null }) })
    .catch(error => { if (live.current) setState(s => ({ ...s, error })) }), [])
  useEffect(() => {
    live.current = true
    load()
    return () => { live.current = false }
  }, [load, version])
  return { ...state, reload: load }
}

function Facts({ category }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  const num = (n) => n.toLocaleString(lang)
  const { limits = {}, enabled, used_bytes: used, item_count: items, protected_count: kept } = category
  const max = limits.max_size_bytes
  const floor = floorBytes(category)
  const free = category.disk_total_bytes > 0
    ? t('storage.facts.disk', { free: bytes(category.disk_free_bytes), total: bytes(category.disk_total_bytes) })
    : null
  const count = t(`storage.facts.${category.category}`, { count: items, n: num(items) })
  const protectedText = kept > 0 ? t('storage.facts.protected', { count: kept, n: num(kept) }) : null
  const counted = [count, protectedText].filter(Boolean).join(', ')

  let parts
  if (!enabled) {
    parts = [counted, free, t('storage.facts.off')]
  } else {
    parts = [
      counted,
      max > 0 ? t('storage.facts.limit', { limit: bytes(max) }) : t('storage.facts.noLimit'),
      free && floor > 0
        ? `${free}, ${t('storage.facts.floor', { floor: bytes(floor) })}${limits.min_free_percent ? ` (${limits.min_free_percent}%)` : ''}`
        : free,
      limits.ttl_seconds > 0 ? t(`storage.facts.ttl_${category.category}`, { span: spanText(limits.ttl_seconds, lang) }) : null,
    ]
  }
  return (
    <p className="stg-facts" data-testid="storage-facts">
      <strong>{bytes(used)}</strong>{' '}{parts.filter(Boolean).join(' · ')}
    </p>
  )
}

// The disk that holds the category: what the category uses of it, and a mark
// at its size limit.
function Bar({ category, title }) {
  const { t } = useTranslation('admin')
  const total = category.disk_total_bytes
  if (!(total > 0)) return null
  const max = category.enabled ? category.limits?.max_size_bytes : 0
  const over = overLimit(category)
  const segment = { '--dk-w': `${percentOf(category.used_bytes, total)}%` }
  const mark = { '--dk-at': `${percentOf(max, total)}%` }
  const label = t('storage.bar.label', { name: title, used: bytes(category.used_bytes), total: bytes(total) })
  return (
    <>
      <div className="dk-meter stg-meter" role="img" aria-label={label}>
        <span className={`dk-meter-seg${over ? ' dk-meter-seg--warn' : ''}`} style={segment} />
        {max > 0 && max <= total && <span className="dk-meter-limit" style={mark} />}
      </div>
      {max > 0 && max <= total && <p className="stg-hint">{t('storage.bar.legend', { total: bytes(total) })}</p>}
    </>
  )
}

function CategoryHead({ id, category, onOpen, onRetry }) {
  const { t } = useTranslation('admin')
  const title = t(`storage.category.${id}`)
  const available = category?.available
  const readable = available && !category.error
  const chip = !available ? ['idle', 'unavailable']
    : category.error ? ['error', 'unreadable']
      : overLimit(category) ? ['warn', 'over'] : category.enabled ? ['ok', 'on'] : ['idle', 'off']
  return (
    <div className="stg-cat">
      <div className="stg-cat__head">
        <h3 className="stg-cat__title" id={`storage-${id}-title`}>{title}</h3>
        <StatusChip tone={chip[0]} label={t(`storage.state.${chip[1]}`)} />
        {readable && (
          <div className="stg-cat__acts">
            <Button size="sm" icon="eye" onClick={() => onOpen(id)}>{t('storage.preview')}</Button>
            <Button size="sm" icon="broom" disabled={!category.enabled} title={category.enabled ? undefined : t('storage.reclaimOff')} onClick={() => onOpen(id)}>
              {t('storage.reclaimNow')}
            </Button>
          </div>
        )}
      </div>
      {readable && <Facts category={category} />}
      {readable && <Bar category={category} title={title} />}
      {available && category.error && (
        <Callout
          tone="error" title={t(`storage.readError.${id}`)}
          actions={<Button size="sm" icon="refresh" onClick={onRetry}>{t('storage.retry')}</Button>}
        >
          <span className="dk-mono stg-break">{category.error}</span>
        </Callout>
      )}
    </div>
  )
}

function RecentDeletions({ events }) {
  const { t, i18n } = useTranslation('admin')
  const lang = i18n.language
  if (!events?.length) return null
  return (
    <section data-testid="storage-events">
      <h3 className="st-h3">{t('storage.events.title')}</h3>
      <div className="dk-table-wrap stg-events__wrap">
        <table className="dk-table dk-table--compact stg-table stg-events">
          <thead>
            <tr>
              <th>{t('storage.events.when')}</th>
              <th>{t('storage.events.item')}</th>
              <th className="dk-num">{t('storage.size')}</th>
              <th>{t('storage.lastUsed')}</th>
              <th>{t('storage.events.reason')}</th>
            </tr>
          </thead>
          <tbody>
            {events.map((e, i) => (
              <tr key={`${e.time}-${e.id}-${i}`}>
                <td className="stg-events__when">{new Date(e.time).toLocaleString(lang, { dateStyle: 'medium', timeStyle: 'short' })}</td>
                <td className="stg-events__item">
                  <span className="stg-name">{e.id}</span>
                  <span className="stg-sub">{t(`storage.category.${e.category}`)}</span>
                </td>
                <td className="dk-num">{bytes(e.size_bytes)}</td>
                <td className="stg-events__used">{agoText(e.last_used, lang)}</td>
                <td className="stg-events__reason">{t(`storage.reasonShort.${e.reason}`)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="stg-hint">{t('storage.events.hint')}</p>
    </section>
  )
}

// The Storage group of Settings: per category what is on disk, the two ways to
// the dry run, and the rows of its settings (drawn by the page, so drafts and
// the Apply bar work as everywhere else). In distributed mode the models of a
// frontend are never reclaimed and the staged files live on the workers.
export default function StorageSection({ distributed, ready, version, renderField, onSwitchOn }) {
  const { t } = useTranslation('admin')
  const { status, error, reload } = useStorageStatus(version)
  const [open, setOpen] = useState(null)

  if (!ready || (!status && !error)) return <SkeletonRows />

  const byId = Object.fromEntries((status?.categories || []).map(c => [c.category, c]))
  const rows = (category) => (
    <div className="st-list">
      {FIELDS.filter(f => f.group === 'storage' && f.category === category).map(f => renderField(f))}
    </div>
  )
  const openDialog = (id) => { reload(); setOpen(id) }
  const allOff = status && !byId.models?.enabled && !byId.outputs?.enabled

  const categorySection = (id) => (
    <section aria-labelledby={`storage-${id}-title`} data-testid={`storage-${id}`}>
      {status && <CategoryHead id={id} category={byId[id]} onOpen={openDialog} onRetry={reload} />}
      {status && !byId[id]?.available && <Callout tone="info">{t(`storage.unavailable.${id}`)}</Callout>}
      {rows(id)}
    </section>
  )

  return (
    <div className="stg" data-testid="storage-group">
      {error && <LoadError title={t('storage.loadError')} error={error} onRetry={reload} />}
      {allOff && (
        <Callout tone="info" title={t('storage.off.title')} testId="storage-all-off">
          {t(distributed ? 'storage.off.bodyDistributed' : 'storage.off.body')}
        </Callout>
      )}
      {distributed && <Callout tone="info" title={t('storage.frontendOnly.title')}>{t('storage.frontendOnly.body')}</Callout>}

      {distributed ? (
        <section aria-labelledby="storage-models-title" data-testid="storage-models">
          <div className="stg-cat">
            <div className="stg-cat__head">
              <h3 className="stg-cat__title" id="storage-models-title">{t('storage.category.models')}</h3>
              <StatusChip tone="idle" label={t('storage.state.unavailable')} />
            </div>
          </div>
          <Callout
            tone="info" title={t('storage.distributedModels.title')}
            actions={<Button size="sm" to="/app/nodes">{t('storage.workers.open')}</Button>}
          >
            {t('storage.distributedModels.body')}
          </Callout>
        </section>
      ) : categorySection('models')}

      {categorySection('outputs')}

      {distributed ? (
        <section aria-labelledby="storage-workers-title" data-testid="storage-workers">
          <div className="stg-cat">
            <div className="stg-cat__head">
              <h3 className="stg-cat__title" id="storage-workers-title">{t('storage.workers.title')}</h3>
              <StatusChip tone="idle" label={t('storage.workers.state')} />
            </div>
          </div>
          <p className="st-note">{t('storage.workers.body')}</p>
          <p className="st-note">{t('storage.workers.models')} <code className="st-key">--reclaim-models-enabled=false</code></p>
          <pre className="stg-code"><code>{WORKER_COMMAND}</code></pre>
        </section>
      ) : (
        <p className="st-note stg-staging-note">{t('storage.noStaging')}</p>
      )}

      <div className="st-list">
        {FIELDS.filter(f => f.group === 'storage' && !f.category).map(f => renderField(f))}
      </div>

      <RecentDeletions events={status?.recent_events} />

      {open && byId[open] && (
        <ReclaimDialog
          category={byId[open]}
          onClose={() => setOpen(null)}
          onRan={reload}
          onSwitchOn={() => { const id = open; setOpen(null); onSwitchOn(id) }}
        />
      )}
    </div>
  )
}
