/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, LoadError, SkeletonRows, StatusChip } from '../ui'
import { storageApi } from '../../utils/api'
import { FIELDS } from '../../utils/settingsSchema'
import { overLimit } from '../../utils/storageReclaim'
import ReclaimDialog from './ReclaimDialog'
import { Bar, Facts, RecentDeletions } from './storageParts'
import './storage.css'

// The flags a worker reads at start. The Storage tab of each worker overrides
// them without a restart.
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
