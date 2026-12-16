/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { nodesApi } from '../../utils/api'
import { Segmented } from '../ui'
import EvictionTag from '../nodes/EvictionTag'
import { EVICTION_MODES, effectKey, evictionBody, evictionOf, reasonKey } from '../nodes/nodeEviction'

// The choice of a node about unloading idle models to make room for a new one:
// Inherit (follow the cluster setting), Allow or Never. It applies as soon as it
// is chosen. Below it, the value in force, the reason in one sentence and what
// the three words mean. A person who may not change it sees the value only.
export default function NodeEviction({ node, cluster, canEdit, onChanged, addToast }) {
  const { t } = useTranslation('swarm')
  // Saves in flight. The choice stays enabled while one runs (a disabled button
  // would drop the keyboard focus); the server keeps the last one it hears.
  const [saving, setSaving] = useState(0)
  const view = evictionOf(node)
  const headingId = `eviction-heading-${node.id}`

  const choose = async mode => {
    if (mode === view.mode) return
    setSaving(n => n + 1)
    try {
      await nodesApi.setLimits(node.id, evictionBody(mode))
      addToast?.(t('eviction.saved', { node: node.name, value: t(`eviction.${mode}`) }), 'success')
      await onChanged?.()
    } catch (error) {
      addToast?.(t('eviction.failed', { node: node.name, error: error.message || String(error) }), 'error')
    } finally {
      setSaving(n => n - 1)
    }
  }

  return (
    <section className="wk-insp__sec wk-evict" aria-labelledby={headingId} data-testid="node-eviction" aria-busy={saving > 0 || undefined}>
      <h3 className="wk-kick" id={headingId}>{t('eviction.title')}</h3>
      {canEdit
        ? (
          <>
            <p className="wk-insp__empty">{t('eviction.intro')}</p>
            <Segmented
              mode="radio" labelledBy={headingId} value={view.mode} onChange={choose} itemTestId="eviction-"
              options={EVICTION_MODES.map(id => ({ id, label: t(`eviction.${id}`) }))}
            />
          </>
        )
        : <p className="wk-insp__empty">{t('eviction.readOnly')}</p>}
      <div className="wk-evict__now" aria-live="polite" data-testid="eviction-now">
        <span className="wk-kick">{t('eviction.inEffect')}</span>
        <div className="wk-evict__value"><EvictionTag node={node} /></div>
        <p>{t(reasonKey(node, cluster))} {t(effectKey(node))}</p>
        <p className="wk-evict__sub">{t('eviction.note')}</p>
        {cluster !== null && cluster !== undefined && (
          <p className="wk-evict__sub">
            {t('eviction.clusterSetting')} <b>{cluster ? t('eviction.on') : t('eviction.off')}</b>.{' '}
            <Link className="dk-link" to="/app/settings?group=memory#settings-field-distributed_memory_eviction">{t('eviction.change')}</Link>
          </p>
        )}
      </div>
      <details className="wk-evict__help">
        <summary>{t('eviction.help.summary')}</summary>
        <dl>
          {EVICTION_MODES.map(id => (
            <div key={id}>
              <dt data-on={canEdit && view.mode === id ? '' : undefined}>
                {t(`eviction.${id}`)}{canEdit && view.mode === id ? <span className="wk-evict__chosen"> {t('eviction.chosen')}</span> : null}
              </dt>
              <dd>{t(`eviction.help.${id}`)}</dd>
            </div>
          ))}
        </dl>
      </details>
    </section>
  )
}
