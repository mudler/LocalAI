/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { adminUsersApi } from '../../utils/api'
import { featureState, followDefault, initialOf, movedQuotaIds, permissionPayload, setFeature, settledQuotas, storedPermissions } from '../../utils/access'
import { relativeTime } from '../../utils/p2p'
import SideSheet from '../SideSheet'
import Icon from '../Icon'
import { Button, Callout, Switch } from '../ui'
// eslint-disable-next-line no-unused-vars
import { AddonAccess, ModelAccess } from './ResourceAccess'

const WINDOW_OPTIONS = [
  { value: '1m', label: '1 minute' },
  { value: '5m', label: '5 minutes' },
  { value: '1h', label: '1 hour' },
  { value: '6h', label: '6 hours' },
  { value: '1d', label: '1 day' },
  { value: '7d', label: '7 days' },
  { value: '30d', label: '30 days' },
]

// A feature whose default the administrator may change (configurable) gets a
// second switch under it: "On by default for users". That switch is saved at
// once for every user whose access does not name the feature, so it is not
// part of the Save of this sheet. Under it the sheet says whether this user
// follows that default or has their own value, with "Use default" to go back.
// stateOf(feature) is { on, explicit }.
function FeatureGroup({ title, features, stateOf, onToggle, onAll, onDefault, onFollow, savingDefault }) {
  const { t } = useTranslation('admin')
  if (!features.length) return null
  return (
    <section className="us-section" aria-label={title}>
      <div className="us-section__head">
        <h3 className="us-h3">{title}</h3>
        <div className="us-section__acts">
          <button type="button" className="us-reset" onClick={() => onAll(features, true)}>All</button>
          <button type="button" className="us-reset" onClick={() => onAll(features, false)}>None</button>
        </div>
      </div>
      <ul className="us-switches">
        {features.map(f => {
          const state = stateOf(f)
          return (
          <li key={f.key} className={f.configurable && onDefault ? 'us-switch us-switch--has-default' : 'us-switch'}>
            <span id={`perm-${f.key}`}>{f.label}</span>
            <button
              type="button" role="switch" className="dk-switch" aria-checked={state.on}
              aria-labelledby={`perm-${f.key}`} onClick={() => onToggle(f)}
            />
            {f.configurable && onDefault && (
              <div className="us-switch us-switch--default" data-testid={`feature-default-${f.key}`}>
                <span>
                  <span id={`perm-default-${f.key}`}>{t('users.sheet.defaultOn')}</span>
                  <span className="us-hint" id={`perm-default-${f.key}-hint`}>{t('users.sheet.defaultOnHint')}</span>
                </span>
                <Switch
                  checked={!!f.default} onChange={(v) => onDefault(f.key, v)} disabled={savingDefault === f.key}
                  labelledBy={`perm-default-${f.key}`} describedBy={`perm-default-${f.key}-hint`} testId={`feature-default-switch-${f.key}`}
                />
              </div>
            )}
            {f.configurable && onDefault && (
              <div className="us-switch us-switch--default" data-testid={`feature-source-${f.key}`}>
                <span className="us-hint">{state.explicit ? t('users.sheet.explicit') : t('users.sheet.followsDefault')}</span>
                {state.explicit && (
                  <Button size="sm" variant="ghost" onClick={() => onFollow(f.key)} aria-label={t('users.sheet.useDefaultFor', { feature: f.label })}>
                    {t('users.sheet.useDefault')}
                  </Button>
                )}
              </div>
            )}
          </li>
          )
        })}
      </ul>
    </section>
  )
}

// What one user may use: features, add-ons, models and limits. Saving writes
// the permissions (the stored keys plus the ones changed here), the model
// allow-list, the add-on access, then the quota rules that were removed, then
// those that changed or are new. The page is told after each step that
// succeeds, so a save that fails half way leaves no stale row behind. The
// add-on save can answer with a warning (the access holds, taking away running
// work did not finish). The sheet then shows it until it is closed: a later
// save writes the form again but does not retry what did not finish.
//
// An administrator has every add-on and model, which the sheet says instead of
// offering choices.
//
// Account actions that do not belong to the access form (reset password, role,
// delete) sit at the bottom and are handled by the page.
//   onFeatureDefault(key, enabled)  saves the default of a configurable
//                                   feature at once; returns a promise
export default function AccessSheet({ user, featureMeta, availableModels, onClose, onSave, addToast, actions, onFeatureDefault, onFailed }) {
  const { t, i18n } = useTranslation('admin')
  // The stored map is what PUT replaces; edits are the changes made here. The
  // switch of a feature the user does not name shows the default in force,
  // read from featureMeta, so it moves when the default changes in this sheet.
  const [stored] = useState(() => storedPermissions(user))
  const [edits, setEdits] = useState({})
  const [allowedModels, setAllowedModels] = useState(user.allowed_models || { enabled: false, models: [] })
  const [allowedAddons, setAllowedAddons] = useState(user.allowed_addons || { enabled: false, addons: [] })
  const [warning, setWarning] = useState('')
  const [quotas, setQuotas] = useState((user.quotas || []).map(q => ({ ...q, _dirty: false })))
  const [deletedQuotaIds, setDeletedQuotaIds] = useState([])
  // The rules as the server holds them, to tell which were moved to another model.
  const [savedQuotas, setSavedQuotas] = useState(user.quotas || [])
  const [saving, setSaving] = useState(false)
  const [savingDefault, setSavingDefault] = useState('')
  // What a save that failed half way did write: names of its steps.
  const [partial, setPartial] = useState([])
  const saveRef = useRef(null)
  const noticeRef = useRef(null)
  const wasSaving = useRef(false)
  // The save button is disabled while saving, which drops the focus: put it on
  // what there is to read, else back on the button.
  useEffect(() => {
    if (wasSaving.current && !saving) (noticeRef.current?.querySelector('[tabindex]') || saveRef.current)?.focus()
    wasSaving.current = saving
  }, [saving])
  const setDefault = onFeatureDefault ? async (key, enabled) => {
    setSavingDefault(key)
    try {
      await onFeatureDefault(key, enabled)
    } finally {
      setSavingDefault('')
    }
  } : null

  const apiFeatures = featureMeta?.api_features || []
  const agentFeatures = featureMeta?.agent_features || []
  const generalFeatures = featureMeta?.general_features || []

  const stateOf = (f) => featureState(stored, edits, f.key, f.default)
  const toggleFeature = (f) => setEdits(prev => setFeature(stored, prev, f.key, !featureState(stored, prev, f.key, f.default).on, f.default))
  const setAllFeatures = (features, value) => {
    setEdits(prev => features.reduce((acc, f) => setFeature(stored, acc, f.key, value, f.default), prev))
  }
  const followFeatureDefault = (key) => setEdits(prev => followDefault(stored, prev, key))
  const addQuota = () => {
    setQuotas(prev => [...prev, {
      id: null, model: '', max_requests: null, max_total_tokens: null, window: '1h',
      current_requests: 0, current_total_tokens: 0, _dirty: true, _new: true,
    }])
  }
  const updateQuota = (idx, field, value) => setQuotas(prev => prev.map((q, i) => i === idx ? { ...q, [field]: value, _dirty: true } : q))
  const removeQuota = (idx) => {
    const q = quotas[idx]
    if (q.id && !q._new) setDeletedQuotaIds(prev => [...prev, q.id])
    setQuotas(prev => prev.filter((_, i) => i !== idx))
  }

  // The quota rules after a save that stopped part way: what the server holds,
  // less what still waits to be deleted, with the changes that were not written
  // still to be saved. The server keeps one rule per model, so a change takes
  // the place (and the id) of the rule of its model.
  const settleQuotas = async (written, toDelete) => {
    // First, and whatever the read below does: a rule that is gone answers 404
    // to a second delete, which would fail every later save.
    const pending = toDelete.filter(id => !written.includes(id))
    setDeletedQuotaIds(pending)
    const data = await adminUsersApi.getQuotas(user.id)
    const fresh = Array.isArray(data) ? data : data.quotas || []
    setQuotas(settledQuotas(quotas, written, fresh, pending))
    setDeletedQuotaIds(pending.filter(id => fresh.some(f => f.id === id)))
    setSavedQuotas(fresh)
    onSave(user.id, { quotas: fresh })
  }

  const handleSave = async () => {
    setSaving(true)
    setPartial([])
    const done = []
    const written = []
    // A failure from here on may follow a write that landed and did not
    // answer, so the limits are read again even when nothing was written.
    let inQuotas = false
    let warned = ''
    const toDelete = [...new Set([...deletedQuotaIds, ...movedQuotaIds(quotas, savedQuotas)])]
    try {
      const explicit = permissionPayload(stored, edits)
      await adminUsersApi.setPermissions(user.id, explicit)
      const effective = {}
      for (const f of [...apiFeatures, ...agentFeatures, ...generalFeatures]) effective[f.key] = featureState(explicit, {}, f.key, f.default).on
      onSave(user.id, { permissions: effective, explicit_permissions: explicit })
      done.push('features')
      await adminUsersApi.setModels(user.id, allowedModels)
      onSave(user.id, { allowed_models: allowedModels })
      done.push('models')
      const addons = { enabled: !!allowedAddons.enabled, addons: allowedAddons.enabled ? (allowedAddons.addons || []) : [] }
      warned = (await adminUsersApi.setAddons(user.id, addons))?.warning || ''
      if (warned) setWarning(warned)
      onSave(user.id, { allowed_addons: addons })
      done.push('addons')
      inQuotas = true
      for (const qid of toDelete) {
        await adminUsersApi.deleteQuota(user.id, qid)
        written.push(qid)
        setSavedQuotas(prev => prev.filter(rule => rule.id !== qid))
      }
      for (const q of quotas) {
        if (q._dirty || q._new) {
          await adminUsersApi.setQuota(user.id, {
            model: q.model,
            max_requests: q.max_requests || null,
            max_total_tokens: q.max_total_tokens || null,
            window: q.window,
          })
          written.push(q)
        }
      }
      // Refetch so the page holds server-assigned ids and current usage.
      let freshQuotas = []
      try {
        const qData = await adminUsersApi.getQuotas(user.id)
        freshQuotas = Array.isArray(qData) ? qData : qData.quotas || []
      } catch {
        freshQuotas = quotas.map(q => ({ ...q, _dirty: false, _new: false }))
      }
      onSave(user.id, { quotas: freshQuotas })
      if (warned || warning) {
        // The sheet stays, so it must hold what the server now holds.
        setQuotas(freshQuotas.map(q => ({ ...q, _dirty: false, _new: false })))
        setDeletedQuotaIds([])
        setSavedQuotas(freshQuotas)
        if (!warned) addToast(t('users.sheet.savedStillWarned'), 'success')
        return
      }
      addToast(`Permissions updated for ${user.name || user.email}`, 'success')
      onClose()
    } catch (err) {
      addToast(`Failed to update permissions: ${err.message}`, 'error')
      if (written.length) done.push('someLimits')
      setPartial(done)
      if (inQuotas) await settleQuotas(written, toDelete).catch(() => {})
      // A write can land and still fail to answer: read the list again.
      onFailed?.()
    } finally {
      setSaving(false)
    }
  }

  const who = user.name || user.email
  const isAdmin = user.role === 'admin'
  const addonsFeature = generalFeatures.find(f => f.key === 'addons')
  const addonsOff = addonsFeature && !stateOf(addonsFeature).on
    ? t('users.sheet.addons.off', { feature: addonsFeature.label })
    : ''
  return (
    <SideSheet
      title={`Access for ${who}`} description={user.name ? user.email : undefined}
      onClose={onClose} closeLabel="Close access sheet" testId="access-sheet" labelId="access-sheet-title" pending={saving}
      footer={isAdmin ? <Button onClick={onClose}>{t('users.sheet.close')}</Button> : <>
        <button type="button" className="dk-btn dk-btn--secondary" onClick={onClose} disabled={saving}>{warning ? t('users.sheet.close') : t('users.cancel')}</button>
        <button ref={saveRef} type="button" className="dk-btn dk-btn--primary" onClick={handleSave} disabled={saving} aria-busy={saving || undefined}>
          {saving ? t('users.sheet.saving') : t('users.sheet.save')}
        </button>
      </>}
    >
      <div className="us-sheet">
        <div ref={noticeRef}>
          {partial.length > 0 && (
            <div className="us-warning">
              <Callout tone="error" role="alert" testId="access-partial" tabIndex={-1}>
                {t('users.sheet.partial', { saved: partial.map(step => t(`users.sheet.step.${step}`)).join(', ') })}
              </Callout>
            </div>
          )}
          {warning && (
            <div className="us-warning">
              <Callout tone="warn" role="alert" title={t('users.sheet.savedWarning')} testId="access-warning" tabIndex={-1}>
                <span className="us-warning__text">{warning}</span>
                <span className="us-warning__text">{t('users.sheet.warnedNote')}</span>
              </Callout>
            </div>
          )}
        </div>
        <p className="us-eyebrow">{t('users.sheet.activity')}</p>
        <dl className="us-stats" data-testid="access-sheet-activity">
          <div className="us-stat">
            <dt>{t('users.columns.lastActive')}</dt>
            <dd>{user.lastActiveAt ? relativeTime(user.lastActiveAt, i18n.language) : t('users.never')}</dd>
          </div>
          <div className="us-stat">
            <dt>{t('users.sheet.apiKeys')}</dt>
            <dd>{user.apiKeyCount ?? 0}</dd>
          </div>
        </dl>

        {isAdmin ? (
          <>
            <p className="us-eyebrow">{t('users.sheet.adminTitle')}</p>
            <p className="us-note">{t('users.sheet.adminNote')}</p>
          </>
        ) : (
          <>
            <p className="us-eyebrow">What they can use</p>
            <FeatureGroup title="API endpoints" features={apiFeatures} stateOf={stateOf} onToggle={toggleFeature} onAll={setAllFeatures} onDefault={setDefault} onFollow={followFeatureDefault} savingDefault={savingDefault} />
            <FeatureGroup title="Agent features" features={agentFeatures} stateOf={stateOf} onToggle={toggleFeature} onAll={setAllFeatures} onDefault={setDefault} onFollow={followFeatureDefault} savingDefault={savingDefault} />
            <FeatureGroup title="Features" features={generalFeatures} stateOf={stateOf} onToggle={toggleFeature} onAll={setAllFeatures} onDefault={setDefault} onFollow={followFeatureDefault} savingDefault={savingDefault} />

            <AddonAccess
              name={who} value={allowedAddons} onChange={setAllowedAddons} off={addonsOff}
              installed={featureMeta?.addons} unavailable={!!featureMeta?.addons_unavailable || !Array.isArray(featureMeta?.addons)}
            />

            <ModelAccess name={who} value={allowedModels} onChange={setAllowedModels} names={Array.isArray(featureMeta?.models) ? availableModels : undefined} />

            <p className="us-eyebrow">Limits</p>
            {/* An edit made while a save runs would be overwritten by its result. */}
            <fieldset className="us-actions" disabled={saving}>
              <section className="us-section" aria-label="Limits">
                {quotas.length === 0 ? (
                  <p className="us-hint us-hint--block"><Icon name="infinity" aria-hidden="true" /> No limits: unlimited access</p>
                ) : (
                  <ul className="us-quotas">
                    {quotas.map((q, idx) => {
                      const reqPct = (q.max_requests && !q._new) ? Math.min(100, Math.round(((q.current_requests ?? 0) / q.max_requests) * 100)) : null
                      const tokPct = (q.max_total_tokens && !q._new) ? Math.min(100, Math.round(((q.current_total_tokens ?? 0) / q.max_total_tokens) * 100)) : null
                      return (
                        <li key={q.id || `new-${idx}`} className="us-quota">
                          <div className="us-quota__head">
                            <div className="dk-select-wrap us-quota__model">
                              <select className="dk-select" aria-label="Model" value={q.model} onChange={e => updateQuota(idx, 'model', e.target.value)}>
                                <option value="">All models</option>
                                {(availableModels || []).map(m => <option key={m} value={m}>{m}</option>)}
                              </select>
                            </div>
                            <div className="dk-select-wrap">
                              <select className="dk-select" aria-label="Window" value={q.window} onChange={e => updateQuota(idx, 'window', e.target.value)}>
                                {WINDOW_OPTIONS.map(w => <option key={w.value} value={w.value}>per {w.label}</option>)}
                              </select>
                            </div>
                            <button type="button" className="dk-btn dk-btn--ghost dk-btn--icon dk-btn--sm" title="Remove rule" aria-label="Remove quota rule" onClick={() => removeQuota(idx)}>
                              <Icon name="trash" />
                            </button>
                          </div>
                          <div className="us-quota__fields">
                            <div className="dk-field">
                              <label className="dk-label" htmlFor={`quota-${idx}-requests`}>Max requests</label>
                              <input
                                id={`quota-${idx}-requests`} type="number" className="dk-input" placeholder="Unlimited" min="0" value={q.max_requests ?? ''}
                                onChange={e => updateQuota(idx, 'max_requests', e.target.value ? parseInt(e.target.value, 10) : null)}
                              />
                              {reqPct !== null && (
                                <span className="us-quota__use">
                                  <span className={`dk-progress${reqPct >= 90 ? ' dk-progress--error' : ''}`} role="progressbar" aria-label="Requests used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={reqPct} style={{ '--dk-value': `${reqPct}%` }}><span className="dk-progress-bar" /></span>
                                  <span className="dk-mono">{q.current_requests ?? 0} / {q.max_requests}</span>
                                </span>
                              )}
                            </div>
                            <div className="dk-field">
                              <label className="dk-label" htmlFor={`quota-${idx}-tokens`}>Max tokens</label>
                              <input
                                id={`quota-${idx}-tokens`} type="number" className="dk-input" placeholder="Unlimited" min="0" value={q.max_total_tokens ?? ''}
                                onChange={e => updateQuota(idx, 'max_total_tokens', e.target.value ? parseInt(e.target.value, 10) : null)}
                              />
                              {tokPct !== null && (
                                <span className="us-quota__use">
                                  <span className={`dk-progress${tokPct >= 90 ? ' dk-progress--error' : ''}`} role="progressbar" aria-label="Tokens used" aria-valuemin="0" aria-valuemax="100" aria-valuenow={tokPct} style={{ '--dk-value': `${tokPct}%` }}><span className="dk-progress-bar" /></span>
                                  <span className="dk-mono">{(q.current_total_tokens ?? 0).toLocaleString()} / {q.max_total_tokens.toLocaleString()}</span>
                                </span>
                              )}
                            </div>
                          </div>
                        </li>
                      )
                    })}
                  </ul>
                )}
                <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm us-add" onClick={addQuota}><Icon name="plus" /> Add rule</button>
              </section>
            </fieldset>
          </>
        )}

        <fieldset className="us-actions" disabled={saving}>{actions}</fieldset>
      </div>
    </SideSheet>
  )
}
