/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo, useReducer, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ModelPicker from '../ModelPicker'
import KeyValueChips from '../nodes/KeyValueChips'
import { rulePlan } from '../../utils/swarm'
import { draftFromRule, draftReducer, draftToConfig, isDraftValid, MODES } from '../../utils/ruleDraft'
import Icon from '../Icon'
import SideSheet from '../SideSheet'
import { Button, Callout, Segmented } from '../ui'

function Presets({ value, onChange, presets, label }) {
  return (
    <div className="sw-presets" role="group" aria-label={label}>
      {presets.map(({ v, l }) => (
        <button key={v} type="button" className="dk-chip dk-chip--sm dk-mono" aria-pressed={value === v} onClick={() => onChange(v)}>{l || v}</button>
      ))}
    </div>
  )
}

// What the draft rule would do with the nodes as they are now, in sentences. It
// is a reading of the roster and the labels; the scheduler also weighs free
// memory and disk when a model loads, which this cannot see.
export function RulePreview({ draft, nodes }) {
  const { t } = useTranslation('swarm')
  const plan = useMemo(() => rulePlan(draft, nodes || []), [draft, nodes])
  const ready = Array.isArray(nodes)
  const names = list => list.map(item => item.name).join(', ')
  let body
  if (!draft.model_name) body = <li>{t('sheet.preview.pickModel')}</li>
  else if (!ready) body = <li>{t('sheet.preview.noRoster')}</li>
  else if (plan.kind === 'placement' && Object.keys(plan.selector).length === 0) body = <li>{t('sheet.preview.needLabels')}</li>
  else if (plan.eligible.length === 0) {
    body = <li data-level="error">{t('sheet.preview.none', { labels: Object.entries(plan.selector).map(([k, v]) => `${k}=${v}`).join(', ') || t('sheet.preview.anyNode') })}</li>
  } else if (plan.kind === 'spread') {
    body = <li><strong className="dk-mono">{draft.model_name}</strong> {t('sheet.preview.spread', { count: plan.eligible.length, nodes: names(plan.eligible) })}</li>
  } else if (plan.kind === 'autoscale') {
    body = <>
      <li><strong className="dk-mono">{draft.model_name}</strong> {t('sheet.preview.autoscale', { count: plan.wanted, nodes: plan.planned.map(p => `${p.node.name}${p.replicas > 1 ? ` ×${p.replicas}` : ''}`).join(', ') })}</li>
      {plan.shortfall > 0 && <li data-level="warn">{t('sheet.preview.shortfall', { count: plan.shortfall })}</li>}
    </>
  } else {
    body = <li><strong className="dk-mono">{draft.model_name}</strong> {t('sheet.preview.placement', { count: plan.eligible.length, nodes: names(plan.eligible) })}</li>
  }
  return (
    <section className="sw-preview" aria-label={t('sheet.preview.title')} data-testid="rule-preview">
      <h3 className="sw-preview__title">{t('sheet.preview.title')} <span className="sw-badge-preview">{t('preview.label')}</span></h3>
      <ul className="sw-preview__list">{body}</ul>
      <p className="sw-note sw-note--quiet">{t('sheet.preview.how')}</p>
    </section>
  )
}

// The editor for one rule, in a side sheet so the list stays in view behind it
// and a rule is easy to look at twice. On a phone it rises from the bottom.
//
//   initial   the rule being edited, or a starting draft for a new one
//   editing   true when `initial` is a saved rule (its model is then fixed)
//   rules     the saved rules: a model has one, so a new rule for such a model
//             replaces it, which the sheet says
//   onEdit    opens a saved rule in place of the new one
export default function RuleSheet({ initial, editing, labels, aliases, nodes, rules, onEdit, onSave, onClose }) {
  const { t } = useTranslation('swarm')
  const [draft, dispatch] = useReducer(draftReducer, initial, draftFromRule)
  const [saving, setSaving] = useState(false)
  const set = field => value => dispatch({ type: 'set', field, value })
  const { mode, modelName, selector, minReplicas, maxReplicas, routePolicy, balanceAbs, balanceRel, minPrefix } = draft
  const hasSelector = Object.keys(selector).length > 0
  const aliasTarget = (aliases || {})[modelName]
  const existing = editing ? null : (rules || []).find(rule => rule.model_name === modelName)
  // One config, read by the preview and sent by Save.
  const config = draftToConfig(draft)

  const submit = async () => {
    setSaving(true)
    try { await onSave(config) } finally { setSaving(false) }
  }

  const modeHelp = mode === 'placement' ? t('sheet.help.placement') : mode === 'spread' ? t('sheet.help.spread') : t('sheet.help.autoscaling')

  return (
    <SideSheet
      title={editing ? t('sheet.editTitle') : t('sheet.newTitle')}
      description={t('sheet.desc')}
      closeLabel={t('sheet.close')}
      labelId="sw-sheet-title"
      testId="rule-sheet"
      bodyClass="sw-sheet__body"
      initialFocus="input:not([readonly]), button.ui-seg__item"
      onClose={onClose}
      footer={(
        <>
          <Button onClick={onClose}>{t('actions.cancel')}</Button>
          <Button variant="primary" disabled={!isDraftValid(draft)} busy={saving} onClick={submit}>{existing ? t('sheet.replace') : t('sheet.save')}</Button>
        </>
      )}
    >
      <div className="dk-field">
        <label className="dk-label" htmlFor="sched-model">{t('sheet.model')}</label>
        {editing ? (
          <input id="sched-model" className="dk-input dk-input--mono" value={modelName} readOnly />
        ) : (
          <ModelPicker id="sched-model" variant="field" allowCustom searchable autoSelect={false} rememberSelection={false} value={modelName} onChange={set('modelName')} placeholder={t('sheet.modelPlaceholder')} />
        )}
        {/* An alias is a stable name for whichever model serves it, so a rule
            on one is a rule on a slot. Say so where it is chosen. */}
        {aliasTarget && (
          <span className="sw-hint"><Icon name="link" /> {t('sheet.aliasNote', { name: modelName, target: aliasTarget })}</span>
        )}
      </div>

      {existing && (
        <Callout
          tone="warn" role="alert" testId="rule-exists"
          actions={<Button size="sm" onClick={() => onEdit(existing)}>{t('sheet.editExisting')}</Button>}
        >
          {t('sheet.exists', { name: modelName })}
        </Callout>
      )}

      <div className="dk-field">
        <span className="dk-label" id="sw-mode-label">{t('sheet.how')}</span>
        <Segmented
          mode="radio"
          labelledBy="sw-mode-label"
          value={mode}
          onChange={set('mode')}
          options={MODES.map(key => ({ id: key, label: t(`sheet.mode.${key}`) }))}
        />
        <span className="sw-hint">{modeHelp}</span>
      </div>

      <div className="dk-field">
        <span className="dk-label">{mode === 'placement' ? t('sheet.selector') : t('sheet.selectorOptional')}</span>
        <KeyValueChips
          pairs={selector}
          onAdd={(key, value) => dispatch({ type: 'selector/add', key, value })}
          onRemove={key => dispatch({ type: 'selector/remove', key })}
          placeholderKey={t('sheet.selectorKey')}
          placeholderValue={t('sheet.selectorValue')}
          ariaLabel={t('sheet.selectorAria')}
          ariaLabelKey={t('sheet.selectorKeyAria')}
          ariaLabelValue={t('sheet.selectorValueAria')}
          addLabel={t('sheet.selectorAdd')}
          suggestions={labels}
        />
        <span className="sw-hint">
          {mode === 'placement' ? t('sheet.selectorHelp.placement') : hasSelector ? t('sheet.selectorHelp.some') : t('sheet.selectorHelp.empty')}
        </span>
      </div>

      {mode === 'autoscaling' && (
        <div className="sw-two">
          <div className="dk-field">
            <label className="dk-label" htmlFor="sched-min">{t('sheet.min')}</label>
            <input id="sched-min" className="dk-input" type="number" min={0} value={minReplicas} onChange={e => set('minReplicas')(parseInt(e.target.value) || 0)} />
            <Presets label={t('sheet.minPresets')} value={minReplicas} onChange={set('minReplicas')} presets={[{ v: 1 }, { v: 2 }, { v: 3 }, { v: 4 }]} />
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="sched-max">{t('sheet.max')}</label>
            <input id="sched-max" className="dk-input" type="number" min={0} value={maxReplicas} onChange={e => set('maxReplicas')(parseInt(e.target.value) || 0)} />
            <Presets label={t('sheet.maxPresets')} value={maxReplicas} onChange={set('maxReplicas')} presets={[{ v: 0, l: t('sheet.noLimit') }, { v: 2 }, { v: 4 }, { v: 8 }]} />
          </div>
        </div>
      )}

      <RulePreview draft={config} nodes={nodes} />

      <div className="dk-field">
        <label className="dk-label" htmlFor="sched-route-policy">{t('sheet.routing')}</label>
        <select id="sched-route-policy" className="dk-select" value={routePolicy} onChange={e => set('routePolicy')(e.target.value)}>
          <option value="">{t('sheet.routingDefault')}</option>
          <option value="round_robin">{t('sheet.routingRound')}</option>
          <option value="prefix_cache">{t('sheet.routingPrefix')}</option>
        </select>
        <span className="sw-hint">{t('sheet.routingHelp')}</span>
      </div>

      {routePolicy === 'prefix_cache' && (
        <div className="sw-three">
          <div className="dk-field">
            <label className="dk-label" htmlFor="sched-min-prefix-match">{t('sheet.minPrefix')}</label>
            <input id="sched-min-prefix-match" className="dk-input" type="number" step="0.05" min="0" max="1" value={minPrefix} onChange={e => set('minPrefix')(parseFloat(e.target.value) || 0)} />
            <span className="sw-hint">{t('sheet.minPrefixHelp')}</span>
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="sched-balance-abs">{t('sheet.balanceAbs')}</label>
            <input id="sched-balance-abs" className="dk-input" type="number" min="0" value={balanceAbs} onChange={e => set('balanceAbs')(parseInt(e.target.value) || 0)} />
            <span className="sw-hint">{t('sheet.balanceAbsHelp')}</span>
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="sched-balance-rel">{t('sheet.balanceRel')}</label>
            <input id="sched-balance-rel" className="dk-input" type="number" step="0.1" min="0" value={balanceRel} onChange={e => set('balanceRel')(parseFloat(e.target.value) || 0)} />
            <span className="sw-hint">{t('sheet.balanceRelHelp')}</span>
          </div>
        </div>
      )}
    </SideSheet>
  )
}
