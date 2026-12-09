/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Callout, EmptyState, LoadError, SkeletonRows } from '../ui'
import HostAccessCard from './HostAccessCard'
import { hostGrantsApi, addonsApi } from '../../utils/addonsClient'
import { useAddonUpgrade } from './useAddonUpgrade'
import ApproveUpgradeDialog, { WaitingBanner } from './ApproveUpgradeDialog'
import BlanketPanel from './BlanketPanel'
import DenySection from './DenySection'
import { describeError, lockWords } from './errors'
import { blanketHolders, pendingApprovals } from './hostGrantsState'

// The Host access page: what each add-on holds on this server, where each
// permission came from, and the switches that revoke it. Administrators only;
// the owner checks again on every call, and only the administrator's own
// browser session can change anything here.
export default function HostAccessView({ grants, api = hostGrantsApi }) {
  const { t } = useTranslation('addons')
  // An approved upgrade runs as the add-on's operation in the upgrade store,
  // outside this page, and the grants are read again whenever one ends.
  const upgrade = useAddonUpgrade(addonsApi, { onChanged: () => grants.reload() })
  const [notice, setNotice] = useState(null)
  const [approving, setApproving] = useState(null)

  const data = grants.data
  const pending = useMemo(() => (data ? pendingApprovals(data) : []), [data])
  const holders = useMemo(() => (data ? blanketHolders(data) : []), [data])

  const run = async (fn, okText) => {
    setNotice(null)
    const { error } = await grants.mutate(fn)
    if (error) setNotice({ tone: 'error', text: describeError(error, t) })
    else if (okText) setNotice({ tone: 'ok', text: okText })
    return !error
  }

  if (grants.status === 'loading') return <SkeletonRows count={3} label={t('hostAccess.loadingPage')} className="ao-skeleton" />
  if (grants.status === 'error') {
    return (
      <LoadError title={t('hostAccess.loadError')} testId="hostaccess-load-error" nothingChanged={false} onRetry={grants.reload}>
        {describeError(grants.error, t)}
      </LoadError>
    )
  }

  const locked = data.locked

  return (
    <div className="ao-host" data-testid="host-access">
      <p className="ao-host__intro">{t('hostAccess.intro')}</p>
      {grants.stale && <Callout tone="info" role="status" className="ao-callout">{t('apps.stale')}</Callout>}
      {locked && <Callout tone="info" testId="host-locked" className="ao-callout">{lockWords(data.lockedReason, t)}</Callout>}
      {notice && <Callout tone={notice.tone} role={notice.tone === 'error' ? 'alert' : 'status'} testId="host-notice" className="ao-callout">{notice.text}</Callout>}
      {pending.map(a => <WaitingBanner key={a.id} addon={a} op={upgrade.opOf(a.id)} note={upgrade.noteOf(a.id)} upgrade={upgrade} full onReview={() => setApproving(a)} />)}

      <section className="ao-host__section" aria-labelledby="host-addons-title">
        <h2 id="host-addons-title" className="ao-host__heading">{t('hostAccess.addonsTitle')}</h2>
        {data.addons.length === 0 && <EmptyState variant="unavailable" title={t('hostAccess.emptyTitle')} body={t('hostAccess.emptyBody')} />}
        {data.addons.map(addon => <HostAccessCard key={addon.id} addon={addon} grants={grants} api={api} run={run} />)}
      </section>

      <DenySection overview={data} api={api} locked={locked} busy={grants.busy} run={run} />
      <BlanketPanel overview={data} api={api} locked={locked} busy={grants.busy} run={run} holders={holders} />

      {approving && (
        <ApproveUpgradeDialog
          addon={approving}
          upgrade={upgrade}
          onClose={() => setApproving(null)}
          onDone={(done) => { setApproving(cur => (cur && cur.id === done.id ? null : cur)); grants.reload(); setNotice({ tone: 'ok', text: t('hostAccess.approve.done', { name: done.title }) }) }}
        />
      )}
    </div>
  )
}
