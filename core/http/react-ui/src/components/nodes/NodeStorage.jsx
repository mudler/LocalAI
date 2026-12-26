/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The Storage tab of one worker: what it keeps on disk, the limits in force and
// where each comes from, the dry run and the run of a reclaim, and what was
// deleted. A value saved here is an override stored in the cluster.
//
// The answer of the server is refreshed while the tab is open; what a person
// has typed is kept apart (`drafts`, held by the page so another tab does not
// lose it), so a refresh never overwrites it.
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { nodesApi } from '../../utils/api'
import { usePolling } from '../../hooks/usePolling'
import { Button, Callout, LoadError, SkeletonRows, StatusChip, Tag } from '../ui'
import { agoText, bytes, overLimit, sizeConversion } from '../../utils/storageReclaim'
import {
  NODE_CATEGORIES, NODE_FIELDS, PROTECTED_CODES, afterSave, categoryOf, draftErrors, fieldCheck, hasOverride,
  keptCode, overrideRows, planOfRun, sourceOf, textIdOf, valueOf, withDraft,
} from '../../utils/nodeStorage'
import ReclaimDialog from '../settings/ReclaimDialog'
import BlockedText from '../settings/BlockedText'
import { Bar, Facts, RecentDeletions } from '../settings/storageParts'
import NodePromptCache from './NodePromptCache'
import '../../pages/settings.css'
import './nodeStorage.css'

const REFRESH_MS = 15_000
const SOURCE_TONE = { override: 'accent', flag: 'warn', default: 'neutral' }

export const NO_DRAFTS = { models: {}, staging: {} }

// The state of GET /api/nodes/{id}/reclaim. An answer that is older than one
// already shown is dropped, so a slow refresh cannot undo a save.
function useNodeStorage(nodeId) {
  const [state, setState] = useState({ view: null, error: null })
  const sent = useRef(0)
  const shown = useRef(0)
  const live = useRef(true)

  const load = useCallback(() => {
    const ticket = ++sent.current
    return nodesApi.storage(nodeId).then(view => {
      if (!live.current || ticket < shown.current) return
      shown.current = ticket
      setState({ view, error: null })
    }).catch(error => {
      if (!live.current || ticket < shown.current) return
      setState(current => ({ ...current, error }))
    })
  }, [nodeId])

  // The answer of a change is newer than any read that is still on its way.
  const take = useCallback((view) => {
    shown.current = ++sent.current
    if (live.current) setState({ view, error: null })
  }, [])

  useEffect(() => {
    live.current = true
    return () => { live.current = false }
  }, [])

  return { ...state, load, take }
}

function valueText(t, key, value) {
  if (key === 'enabled') return t(value ? 'storage.state.on' : 'storage.state.off')
  return value === '' ? t('storage.node.empty') : value
}

function FieldRow({ category, state, field, drafts, saving, onDraft, onUseWorker }) {
  const { t } = useTranslation('admin')
  const textId = textIdOf(category)
  const { key } = field
  const dirty = key in drafts
  const value = dirty ? drafts[key] : valueOf(state, key)
  const source = sourceOf(state, key)
  const problem = dirty ? draftErrors({ [key]: value })[key] : ''
  const conversion = !problem && field.check ? sizeConversion(fieldCheck(key), value) : null
  const id = `node-storage-${category}-${key}`
  const label = t(`storage.node.fields.${textId}.${key}.label`)
  const describedBy = [`${id}-desc`, problem ? `${id}-error` : null].filter(Boolean).join(' ')

  return (
    <div className="st-row" data-bool={key === 'enabled' || undefined} data-draft={dirty || undefined} data-testid={`node-storage-field-${category}-${key}`}>
      <div className="st-row__main">
        <div className="st-row__title">
          <label className="st-row__label" htmlFor={id}>{label}</label>
          {dirty && <span className="st-tag" data-tone="draft">{t('storage.node.notSaved')}</span>}
        </div>
        <p className="st-row__desc" id={`${id}-desc`}>{t(`storage.node.fields.${textId}.${key}.desc`)}</p>
        {conversion && <p className="st-row__desc st-row__extra">{t('storage.conversion', conversion)}</p>}
        {problem && <p className="st-row__error" id={`${id}-error`} role="alert">{t(`storage.errors.${problem}`)}</p>}
        <div className="st-row__meta">
          <Tag tone={SOURCE_TONE[source] || 'neutral'} testId={`node-storage-source-${category}-${key}`}>{t(`storage.node.source.${source}`)}</Tag>
          {source === 'override' && (
            <button type="button" className="st-reset" disabled={saving} onClick={() => onUseWorker(category, key)} aria-label={`${t('storage.node.useWorker')}: ${label}`}>
              {t('storage.node.useWorker')}
            </button>
          )}
        </div>
      </div>
      <div className="st-row__control">
        {key === 'enabled' ? (
          // A checkbox, not a switch: it waits for Save with the rest.
          <input id={id} type="checkbox" className="dk-check" checked={Boolean(value)} aria-describedby={describedBy} onChange={e => onDraft(category, key, e.target.checked)} />
        ) : (
          <input
            id={id} className="dk-input dk-input--mono st-short" value={value} autoComplete="off" spellCheck={false}
            placeholder={t(`storage.node.fields.${textId}.${key}.placeholder`)}
            aria-invalid={problem ? true : undefined} aria-describedby={describedBy}
            onChange={e => onDraft(category, key, e.target.value)}
          />
        )}
      </div>
    </div>
  )
}

function ModelList({ state }) {
  const { t, i18n } = useTranslation('admin')
  const models = state.models || []
  if (models.length === 0) return <p className="nst-empty" data-testid="node-storage-empty">{t('storage.node.nothingStaged')}</p>
  return (
    <>
      <div className="dk-table-wrap nst-models__wrap" tabIndex={0} role="region" aria-label={t('storage.node.models.caption')}>
        <table className="dk-table dk-table--compact stg-table nst-models">
          <caption className="dk-sr-only">{t('storage.node.models.caption')}</caption>
          <thead>
            <tr>
              <th scope="col">{t('storage.node.models.model')}</th>
              <th scope="col">{t('storage.node.models.kept')}</th>
              <th scope="col">{t('storage.lastUsed')}</th>
              <th scope="col" className="dk-num">{t('storage.size')}</th>
            </tr>
          </thead>
          <tbody>
            {models.map(model => {
              const why = keptCode(state, model)
              const known = why === 'off' || PROTECTED_CODES.includes(why)
              return (
                <tr key={model.id}>
                  <td className="nst-models__name"><span className="stg-name">{model.id}</span></td>
                  <td className="nst-models__kept">
                    {!why ? t('storage.node.models.deletable') : (
                      <>
                        <Tag>{known ? t(`storage.node.models.tag.${why}`) : why}</Tag>
                        {known && <span className="stg-sub">{t(`storage.why.staged.${why}`)}</span>}
                      </>
                    )}
                  </td>
                  <td className="nst-models__used">{agoText(model.last_used, i18n.language)}</td>
                  <td className="dk-num nst-models__size">
                    {bytes(model.size_bytes)}
                    {!why && model.reclaimable_bytes < model.size_bytes && <span className="stg-sub">{t('storage.node.models.frees', { size: bytes(model.reclaimable_bytes) })}</span>}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {state.models_total > models.length && (
        <p className="stg-hint">{t('storage.dialog.listed', { shown: models.length, total: state.models_total.toLocaleString(i18n.language) })}</p>
      )}
    </>
  )
}

function SaveBar({ category, drafts, saving, error, onSave, onDiscard }) {
  const { t } = useTranslation('admin')
  const count = Object.keys(drafts).length
  const bad = Object.keys(draftErrors(drafts)).length > 0
  return (
    <div className="nst-savebar" data-testid={`node-storage-savebar-${category}`}>
      {error && <p className="st-row__error nst-savebar__error" role="alert">{error}</p>}
      <p className="nst-savebar__text">
        <strong>{t('storage.node.unsaved', { count })}</strong> {t('storage.node.useSaved')}
      </p>
      <div className="nst-savebar__acts">
        <Button size="sm" disabled={saving} onClick={() => onDiscard(category)}>{t('storage.node.discard')}</Button>
        <Button size="sm" variant="primary" busy={saving} disabled={saving || bad} onClick={() => onSave(category)}>{t('storage.node.save')}</Button>
      </div>
    </div>
  )
}

function Category({ category, state, override, drafts, saving, error, open, onToggle, onDraft, onSave, onDiscard, onUseWorker, onUseWorkerAll, onPreview, onRetry }) {
  const { t } = useTranslation('admin')
  const textId = textIdOf(category)
  const title = t(`storage.node.category.${textId}`)
  const data = categoryOf(state)
  const code = state.unavailable_reason || ''
  const chip = state.error ? ['error', 'unreadable']
    : code === 'disabled' ? ['idle', 'off']
      : code ? ['idle', 'unavailable'] : overLimit(data) ? ['warn', 'over'] : ['ok', 'on']
  const dirty = Object.keys(drafts).length > 0
  // The staged files are off by default, and their limits mean nothing until
  // they are on: they stay folded until asked for.
  const foldable = category === 'staging' && !data.enabled && !dirty
  const shown = !foldable || open
  const fieldsId = `node-storage-${category}-fields`
  const why = code && (
    <Callout
      tone={code === 'disabled' ? 'info' : 'warn'} testId={`node-storage-block-${category}`}
      actions={code === 'disabled' ? null : <Button size="sm" icon="refresh" onClick={onRetry}>{t('storage.node.checkAgain')}</Button>}
    >
      <BlockedText
        block={{ code, message: code === 'disabled' ? '' : state.message }}
        hint={code === 'disabled' && foldable ? t('storage.node.block.disabled.hintFolded') : undefined}
      />
    </Callout>
  )

  return (
    <section aria-labelledby={`node-storage-${category}-title`} data-testid={`node-storage-${category}`}>
      <div className="stg-cat">
        <div className="stg-cat__head">
          <h3 className="stg-cat__title" id={`node-storage-${category}-title`}>{title}</h3>
          <StatusChip tone={chip[0]} label={t(`storage.state.${chip[1]}`)} />
          {!state.error && (
            // No preview while a change is on its way: its plan could show the
            // old limits and the run that follows use the new ones.
            <div className="stg-cat__acts">
              <Button size="sm" icon="eye" disabled={saving} onClick={() => onPreview(category)}>{t('storage.preview')}</Button>
              <Button
                size="sm" icon="broom" disabled={saving || Boolean(code)} onClick={() => onPreview(category)}
                title={code === 'disabled' ? t('storage.node.reclaimOff') : code ? t('storage.node.reclaimBlocked') : undefined}
              >
                {t('storage.reclaimNow')}
              </Button>
            </div>
          )}
        </div>
        {!state.error && <Facts category={data} textId={textId} />}
        {!state.error && <Bar category={data} title={title} />}
        {state.error && (
          <Callout tone="error" title={t(`storage.node.readError.${textId}`)} actions={<Button size="sm" icon="refresh" onClick={onRetry}>{t('storage.retry')}</Button>}>
            <span className="dk-mono stg-break">{state.error}</span>
          </Callout>
        )}
      </div>
      {why}
      {foldable && (
        <div>
          <Button size="sm" icon={open ? 'chevron-up' : 'chevron-down'} aria-expanded={open} aria-controls={fieldsId} onClick={onToggle}>
            {t(open ? 'storage.node.hideLimits' : 'storage.node.showLimits')}
          </Button>
        </div>
      )}
      <div className="st-list" id={fieldsId} hidden={!shown}>
        {shown && NODE_FIELDS.map(field => (
          <FieldRow
            key={field.key} category={category} state={state} field={field} drafts={drafts} saving={saving}
            onDraft={onDraft} onUseWorker={onUseWorker}
          />
        ))}
      </div>
      {dirty ? (
        <SaveBar category={category} drafts={drafts} saving={saving} error={error} onSave={onSave} onDiscard={onDiscard} />
      ) : (
        <>
          {error && <p className="st-row__error" role="alert">{error}</p>}
          {hasOverride(override, category) && (
            <div><Button size="sm" icon="undo" disabled={saving} onClick={() => onUseWorkerAll(category)}>{t('storage.node.useWorkerAll')}</Button></div>
          )}
        </>
      )}
      {category === 'models' && !state.error && <ModelList state={state} />}
    </section>
  )
}

// A worker that does not answer: what an admin stored for it can be read and
// removed, not added or changed.
function Offline({ view, saving, error, onRemove, onRetry }) {
  const { t } = useTranslation('admin')
  const rows = overrideRows(view.override)
  return (
    <>
      <Callout tone="warn" testId="node-storage-offline" actions={<Button size="sm" icon="refresh" onClick={onRetry}>{t('storage.node.checkAgain')}</Button>}>
        <BlockedText block={{ code: 'offline', message: view.message }} />
      </Callout>
      <section aria-labelledby="node-storage-set-title">
        <h3 className="st-h3" id="node-storage-set-title">{t('storage.node.setHere.title')}</h3>
        {error && <p className="st-row__error" role="alert">{error}</p>}
        {rows.length === 0 ? <p className="nst-empty">{t('storage.node.setHere.none')}</p> : (
          <>
            <table className="dk-table dk-table--compact stg-table nst-set">
              <thead>
                <tr>
                  <th scope="col">{t('storage.node.setHere.setting')}</th>
                  <th scope="col">{t('storage.node.setHere.value')}</th>
                  <th scope="col"><span className="dk-sr-only">{t('storage.node.setHere.remove')}</span></th>
                </tr>
              </thead>
              <tbody>
                {rows.map(row => {
                  const label = t(`storage.node.fields.${textIdOf(row.category)}.${row.key}.label`)
                  const where = t(`storage.node.category.${textIdOf(row.category)}`)
                  return (
                    <tr key={`${row.category}-${row.key}`}>
                      <td>{label}<span className="stg-sub">{where}</span></td>
                      <td className="dk-mono nst-set__value">{valueText(t, row.key, row.value)}</td>
                      <td className="dk-num">
                        <button type="button" className="st-reset" disabled={saving} onClick={() => onRemove(row.category, row.key)} aria-label={`${t('storage.node.setHere.remove')}: ${label}, ${where}`}>
                          {t('storage.node.setHere.remove')}
                        </button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
            <p className="stg-hint">{t('storage.node.setHere.hint')}</p>
          </>
        )}
      </section>
    </>
  )
}

function loadTitle(error) {
  if (error.status === 403) return 'storage.node.forbidden'
  if (error.status === 404) return 'storage.node.gone'
  return 'storage.node.loadError'
}

export default function NodeStorage({ node, drafts, setDrafts, addToast }) {
  const { t } = useTranslation('admin')
  const { view, error, load, take } = useNodeStorage(node.id)
  const [saving, setSaving] = useState({})
  const [failed, setFailed] = useState({})
  const [open, setOpen] = useState(false)
  const [dialog, setDialog] = useState(null)

  usePolling(load, REFRESH_MS, { immediate: false })
  // Read at once, and again as soon as the page sees the worker change state.
  useEffect(() => { load() }, [load, node.status])

  // The answer of a change is the new state.
  const change = async (category, call, success) => {
    setSaving(current => ({ ...current, [category]: true }))
    setFailed(current => ({ ...current, [category]: '' }))
    try {
      take(await call())
      addToast?.(success, 'success')
      return true
    } catch (err) {
      setFailed(current => ({ ...current, [category]: t('storage.node.saveFailed', { message: err.message }) }))
      return false
    } finally {
      setSaving(current => ({ ...current, [category]: false }))
    }
  }

  const onDraft = (category, key, value) => setDrafts(current => ({
    ...current,
    [category]: withDraft(current[category], view.categories.find(c => c.category === category), key, value),
  }))
  const onDiscard = (category) => {
    setDrafts(current => ({ ...current, [category]: {} }))
    setFailed(current => ({ ...current, [category]: '' }))
  }
  const onSave = async (category) => {
    const patch = drafts[category]
    if (await change(category, () => nodesApi.setStorage(node.id, { [category]: patch }), t('storage.node.saved', { name: node.name }))) {
      setDrafts(current => ({ ...current, [category]: afterSave(current[category], patch) }))
    }
  }
  // Removing an override applies at once.
  const onUseWorker = async (category, key) => {
    if (await change(category, () => nodesApi.setStorage(node.id, { [category]: { [key]: null } }), t('storage.node.workerValue'))) {
      setDrafts(current => {
        const next = { ...current[category] }
        delete next[key]
        return { ...current, [category]: next }
      })
    }
  }
  const onSaveLowMark = (patch) => change('prompt_cache', () => nodesApi.setStorage(node.id, { prompt_cache: patch }), t('storage.node.cache.saved', { name: node.name }))
  const onUseWorkerAll = (category) => change(category, () => nodesApi.clearStorage(node.id, category), t('storage.node.workerValues'))

  const onPreview = (category) => {
    const state = view.categories.find(c => c.category === category)
    setDialog({ category, data: categoryOf(state) })
    load()
  }
  const onChangeLimits = () => {
    const category = dialog.category
    setDialog(null)
    if (category === 'staging') setOpen(true)
    // After the dialog has returned the focus to the button that opened it.
    setTimeout(() => document.getElementById(`node-storage-${category}-max_size`)?.focus(), 0)
  }

  if (!view) {
    return error
      ? <LoadError title={t(loadTitle(error))} error={error} onRetry={load} />
      : <SkeletonRows />
  }

  // Why the open dialog may not delete, as of the last refresh.
  const blockNow = () => {
    if (!view.supported || !view.reachable) return { code: 'offline', message: view.message }
    const state = view.categories.find(c => c.category === dialog.category)
    return state?.unavailable_reason ? { code: state.unavailable_reason, message: state.message } : null
  }

  let body
  if (!view.supported) {
    const reason = ['older_worker', 'pending', 'not_a_backend_node'].includes(view.reason) ? view.reason : 'older_worker'
    body = (
      <Callout
        tone="info" testId="node-storage-unsupported"
        actions={reason === 'older_worker' ? <Button size="sm" to="/app/updates">{t('storage.node.unsupported.updates')}</Button> : null}
      >
        <strong>{t(`storage.node.unsupported.${reason}.title`)}</strong>{' '}{t(`storage.node.unsupported.${reason}.body`)}
      </Callout>
    )
  } else if (!view.reachable) {
    body = (
      <Offline view={view} saving={Object.values(saving).some(Boolean)} error={failed.models || failed.staging} onRemove={onUseWorker} onRetry={load} />
    )
  } else {
    body = (
      <>
        <p className="st-note">{t('storage.node.intro')}</p>
        {view.override?.revision > 0 && !view.override_applied && <Callout tone="info">{t('storage.node.notApplied')}</Callout>}
        {NODE_CATEGORIES.map(category => {
          const state = view.categories.find(c => c.category === category)
          if (!state) return null
          return (
            <Category
              key={category} category={category} state={state} override={view.override} drafts={drafts[category]}
              saving={Boolean(saving[category])} error={failed[category]} open={open} onToggle={() => setOpen(v => !v)}
              onDraft={onDraft} onSave={onSave} onDiscard={onDiscard} onUseWorker={onUseWorker} onUseWorkerAll={onUseWorkerAll}
              onPreview={onPreview} onRetry={load}
            />
          )
        })}
        <RecentDeletions events={view.recent_events} hint={t('storage.node.eventsHint')} nameOf={(c) => t(`storage.node.category.${textIdOf(c)}`)} />
      </>
    )
  }

  return (
    <div className="stg nst" data-testid="node-storage">
      {error && (
        <Callout tone="warn" testId="node-storage-stale" actions={<Button size="sm" icon="refresh" onClick={load}>{t('storage.retry')}</Button>}>
          <strong>{t(loadTitle(error))}</strong> {t('storage.node.stale')}
        </Callout>
      )}
      {view.prompt_cache && (
        <NodePromptCache cache={view.prompt_cache} saving={Boolean(saving.prompt_cache)} error={failed.prompt_cache} onSave={onSaveLowMark} />
      )}
      {body}
      {dialog && (
        <ReclaimDialog
          category={dialog.data}
          textId={textIdOf(dialog.category)}
          request={async (dryRun) => planOfRun(await nodesApi.runStorage(node.id, dialog.category, dryRun), dryRun)}
          block={blockNow()}
          onClose={() => setDialog(null)}
          onRan={load}
          onChangeLimits={onChangeLimits}
        />
      )}
    </div>
  )
}
