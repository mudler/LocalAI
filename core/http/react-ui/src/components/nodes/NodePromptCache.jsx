/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The disk prompt cache of one worker, at the top of its Storage tab: its
// state, what is missing and why LocalAI did not free it, and the low free
// space mark of this node. The alerts of a paused cache open here.
import { useEffect, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Button, Callout, StatusChip } from '../ui'
import { bytes } from '../../utils/storageReclaim'
import { formatBytesUp, promptCacheNeedsSpace, promptCacheNumbers, reclaimCause } from '../../utils/promptCache'
import { lowMarkPatch, lowMarkSource, lowMarkWaiting } from '../../utils/nodePromptCache'
import { revealById } from '../../utils/reveal'

const TONES = { on: 'ok', paused_low_disk: 'warn', disabled_disk_full: 'error', unknown: 'idle' }

export default function NodePromptCache({ cache, saving, error, onSave }) {
  const { t } = useTranslation('admin')
  const [draft, setDraft] = useState(null)
  // The alerts link here: the tab sits under the charts of the node page.
  const { hash, key: visit } = useLocation()
  useEffect(() => {
    if (hash === '#node-prompt-cache') requestAnimationFrame(() => revealById('node-prompt-cache'))
  }, [hash, visit])
  const st = cache.status || {}
  const override = cache.low_free_override_mib || 0
  const on = cache.reported && cache.enabled
  const state = !cache.reported ? 'noReport' : !cache.enabled ? 'off' : TONES[st.state] ? st.state : 'unknown'
  const needsSpace = on && promptCacheNeedsSpace(st)
  const num = promptCacheNumbers(st)
  const value = draft ?? (override ? String(override) : '')
  const patch = lowMarkPatch(value, override)
  const source = lowMarkSource(cache)

  const save = async (next) => {
    if (await onSave(next)) setDraft(null)
  }

  return (
    <section id="node-prompt-cache" aria-labelledby="node-cache-title" data-testid="node-prompt-cache">
      <div className="stg-cat">
        <div className="stg-cat__head">
          <h3 className="stg-cat__title" id="node-cache-title">{t('storage.node.cache.title')}</h3>
          <StatusChip tone={TONES[state] || 'idle'} label={t(`storage.node.cache.state.${state}`)} testId="node-prompt-cache-state" />
        </div>
      </div>

      {!cache.reported && (
        <Callout tone="info" testId="node-prompt-cache-unreported">
          {t('storage.node.cache.unreported')} {cache.error && <span className="dk-mono stg-break">{cache.error}</span>}
        </Callout>
      )}

      {needsSpace && num.short > 0 && (
        <Callout tone={st.state === 'disabled_disk_full' ? 'error' : 'warn'} testId="node-prompt-cache-action">
          <strong>{t('storage.node.cache.free', { size: formatBytesUp(num.short) })}</strong>
          <p data-testid="node-prompt-cache-cause">
            {t(`storage.node.cache.cause.${reclaimCause(st, { on: cache.reclaim_on, dry_run: cache.reclaim_dry_run })}`, { size: bytes(st.reclaimed?.bytes || 0) })}
          </p>
          <p data-testid="node-prompt-cache-by-hand">{t(st.shares_models_disk ? 'storage.node.cache.byHandModels' : 'storage.node.cache.byHandCache')}</p>
        </Callout>
      )}
      {needsSpace && num.short === 0 && <Callout tone="info">{t('storage.node.cache.nextCheck')}</Callout>}

      {on && (
        <div data-testid="node-prompt-cache-facts">
          {st.total_bytes > 0 && <p className="st-note">{t('storage.node.cache.freeSpace', { free: bytes(num.free), total: bytes(num.total) })}</p>}
          {num.low > 0 && <p className="st-note">{t(`storage.node.cache.mark.${source}`, { size: bytes(num.low) })}</p>}
          {needsSpace && num.short > 0 && <p className="st-note">{t('storage.node.cache.short', { size: formatBytesUp(num.short) })}</p>}
          <p className="st-note">{t('storage.node.cache.entries', { count: cache.files || 0, size: bytes(cache.bytes || 0) })}</p>
        </div>
      )}
      {on && <p className="stg-hint" data-testid="node-prompt-cache-scope">{t('storage.node.cache.scope')}</p>}

      <div className="st-list">
        <div className="st-row" data-draft={patch !== undefined || undefined}>
          <div className="st-row__main">
            <div className="st-row__title">
              <label className="st-row__label" htmlFor="node-cache-low-free">{t('storage.node.cache.lowFree.label')}</label>
            </div>
            <p className="st-row__desc" id="node-cache-low-free-desc">{t('storage.node.cache.lowFree.desc')}</p>
            {lowMarkWaiting(cache) && <p className="st-row__desc st-row__extra" data-testid="node-prompt-cache-waiting">{t('storage.node.cache.waiting')}</p>}
            {patch === null && <p className="st-row__error" role="alert">{t('storage.node.cache.lowFree.invalid')}</p>}
            {error && <p className="st-row__error" role="alert">{error}</p>}
          </div>
          <div className="st-row__control nst-mark">
            <input
              id="node-cache-low-free" className="dk-input dk-input--mono st-short" value={value} inputMode="numeric" autoComplete="off"
              placeholder={cache.cluster_low_free_mib ? String(cache.cluster_low_free_mib) : t('storage.node.cache.lowFree.automatic')}
              aria-invalid={patch === null || undefined} aria-describedby="node-cache-low-free-desc"
              onChange={e => setDraft(e.target.value)}
            />
            <Button size="sm" variant="primary" busy={saving} disabled={saving || !patch} onClick={() => save(patch)} data-testid="node-prompt-cache-save">
              {t('storage.node.save')}
            </Button>
            {override > 0 && (
              <Button size="sm" icon="undo" disabled={saving} onClick={() => save({ low_free_mib: null })} data-testid="node-prompt-cache-reset">
                {t('storage.node.cache.useCluster')}
              </Button>
            )}
          </div>
        </div>
      </div>
    </section>
  )
}
