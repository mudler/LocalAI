/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { SwitchGroup, SwitchRow } from '../chat/SwitchList'
import ConfirmDialog from '../ConfirmDialog'
import { opNote } from './HostAccessList'
import { isLocalFile } from './fileInstall'
import { stateChip } from './addonState'
import { editedOps, groupOps, opEditable, pageOps } from './hostGrantsState'

const SOURCE_KEY = { deployment: 'deployment', you: 'you', blanket: 'blanket' }

function when(at, language) {
  const ms = Date.parse(at)
  if (!at || Number.isNaN(ms)) return ''
  try { return new Date(ms).toLocaleDateString(language || undefined, { dateStyle: 'medium' }) } catch { return at.slice(0, 10) }
}

// What one add-on holds on this server, where each permission came from, and
// the switches that revoke it. The Host access page lists one per add-on; the
// add-on's own page shows its one. `run` sends a change and reports it.
export default function HostAccessCard({ addon, grants, api, run, heading }) {
  const { t, i18n } = useTranslation('addons')
  const [confirm, setConfirm] = useState(null)
  const data = grants.data
  const locked = data.locked
  const setOne = (name, next) => {
    const ops = editedOps(addon, { [name]: next })
    const op = pageOps(addon).find(o => o.name === name)
    const go = () => run(() => api.setOps(addon.id, { revision: data.revision, ops }))
    if (!next && op && op.required) setConfirm({ kind: 'stop', op, go })
    else go()
  }
  const revokeAll = () => run(() => api.revoke(addon.id, data.revision))
  const keepOwn = (names) => run(() => api.setOps(addon.id, { revision: data.revision, ops: editedOps(addon, {}), keep: names }))
  const ops = pageOps(addon)
  const stateKey = stateChip({ state: addon.state }).key
  const blanketOps = ops.filter(o => o.source === 'blanket' && o.status === 'allowed').map(o => o.name)
  const holdsUi = ops.some(o => o.status === 'allowed' && o.source !== 'deployment')
  const stoppedText = addon.stopped ? t('hostAccess.stopped', { ops: addon.stopped }) : ''
  return (
    <article className="ao-host-card" data-testid="host-addon" data-app={addon.id} aria-labelledby={`host-${addon.id}`}>
      <header className="ao-host-card__head">
        <div>
          <h3 id={`host-${addon.id}`} className="ao-host-card__title">{heading || addon.title}</h3>
          <span className="ao-note">{heading ? t('permissions.serverNote') : [addon.version, t(`state.${stateKey}`)].filter(Boolean).join(' · ')}</span>
        </div>
        <div className="ao-host-card__acts">
          {blanketOps.length > 0 && !locked && (
            <Button size="sm" variant="ghost" disabled={grants.busy} onClick={() => keepOwn(blanketOps)} data-testid="host-keep-own" aria-label={t('hostAccess.keepOwnNamed', { name: addon.title })}>{t('hostAccess.keepOwn')}</Button>
          )}
          {holdsUi && !locked && (
            <Button size="sm" variant="ghost" disabled={grants.busy} onClick={() => setConfirm({ kind: 'revoke', go: revokeAll })} data-testid="host-revoke-all" aria-label={t('hostAccess.revokeAllNamed', { name: addon.title })}>{t('hostAccess.revokeAll')}</Button>
          )}
        </div>
      </header>
      {isLocalFile(addon.sourceId) && <Callout tone="warn" testId="host-local-file" className="ao-callout" title={t('file.unsignedTitle')}>{t('file.hostNotice')}</Callout>}
      {stoppedText && <Callout tone="warn" testId="host-stopped" className="ao-callout">{stoppedText}</Callout>}
      {addon.identityMismatch && <Callout tone="warn" testId="host-mismatch" className="ao-callout" actions={!locked && <Button size="sm" disabled={grants.busy} onClick={revokeAll}>{t('hostAccess.removeStale')}</Button>}>{t('hostAccess.identityMismatch')}</Callout>}
      {addon.newOptional.length > 0 && <Callout tone="info" testId="host-new-optional" className="ao-callout">{t('hostAccess.newOptional', { ops: addon.newOptional.join(', ') })}</Callout>}
      {ops.length === 0 && <p className="ao-note">{t('hostAccess.asksNothing')}</p>}
      {groupOps(ops).map(g => (
        <SwitchGroup key={g.family} title={t(`hostAccess.family.${g.family}`, { defaultValue: g.family })} testId={`host-group-${g.family}`}>
          {g.ops.map(op => {
            const on = op.status === 'allowed'
            const note = opNote(op, t)
            const stale = addon.noLongerRequested.some(o => o.name === op.name)
            const by = [on && op.source ? t(`hostAccess.source.${SOURCE_KEY[op.source]}`) : '', on ? when(op.at, i18n.language) : ''].filter(Boolean).join(' · ')
            return (
              <SwitchRow
                key={op.name}
                name={op.title}
                blurb={op.text}
                desc={stale ? t('hostAccess.noLongerRequested') : on && op.source === 'deployment' ? t('hostAccess.fileEntry') : note.desc}
                reason={op.status === 'blocked' || op.status === 'unsupported' ? note.reason : undefined}
                meta={by || (op.risk ? t(`hostAccess.risk.${op.risk}`) : undefined)}
                metaKind={on ? op.source : undefined}
                checked={on}
                disabled={grants.busy || !opEditable(op, locked)}
                onChange={(next) => setOne(op.name, next)}
                stacked
                testId="host-op"
                data={{ op: op.name, status: op.status, source: op.source || undefined, app: addon.id }}
              />
            )
          })}
        </SwitchGroup>
      ))}
      <ConfirmDialog
        open={Boolean(confirm)}
        danger
        title={confirm ? t(confirm.kind === 'stop' ? 'hostAccess.confirm.stopTitle' : 'hostAccess.confirm.revokeTitle', { name: addon.title }) : ''}
        message={confirm ? <p>{confirm.kind === 'stop' ? t('hostAccess.confirm.stopBody', { name: addon.title, op: confirm.op.title }) : t('hostAccess.confirm.revokeBody', { name: addon.title })}</p> : null}
        confirmLabel={confirm ? t(confirm.kind === 'stop' ? 'hostAccess.confirm.stopAction' : 'hostAccess.revokeAll') : ''}
        onConfirm={() => { const c = confirm; setConfirm(null); c.go() }}
        onCancel={() => setConfirm(null)}
      />
    </article>
  )
}
