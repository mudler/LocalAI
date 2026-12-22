/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Dialog from '../components/Dialog'
import Icon from '../components/Icon'
import { HubHeader } from '../components/hub/HubHeader'
import P2PTabs, { P2P_GROUPS_PATH } from '../components/p2p/P2PTabs'
import ShareModal from '../components/p2p/sharing/ShareModal'
import WorkerJoinModal from '../components/p2p/sharing/WorkerJoinModal'
import { Button, Callout, EmptyState, LoadError, SkeletonRows, StatusChip, Tabs, Tag, useLoad } from '../components/ui'
import { p2pSharesApi } from '../utils/api'
import { shortPeer } from '../utils/p2p'
import { KIND_ICON, audienceCount, deviceCards, exposedTools, stateTone } from '../utils/sharing'
import '../components/p2p/p2p.css'
import '../components/p2p/sharing/sharing.css'

// How often "Shared with me" asks the paired instances again.
const REFRESH_MS = 15_000

// Cluster -> Sharing: the sharing center. "I share" lists what this instance
// offers (folders, collections, agents, workers) with its audience and state;
// "Shared with me" lists what the paired instances offer it. One Share modal
// makes or edits a share. The audience comes from the sharing groups, which
// have their own page.
export default function Sharing() {
  const { t } = useTranslation('p2p')
  const { addToast } = useOutletContext() || {}
  const [tab, setTab] = useState('mine')
  const [modal, setModal] = useState(null) // null, { share? }
  const [revoking, setRevoking] = useState(null)
  const [lease, setLease] = useState(null)
  const mine = useLoad(async () => {
    const [shares, leases] = await Promise.all([p2pSharesApi.list(), p2pSharesApi.leases().catch(() => [])])
    return { shares: shares?.shares || [], leases: Array.isArray(leases) ? leases : [] }
  }, [])
  const theirs = useLoad(() => p2pSharesApi.sharedWithMe(), [])
  const reloadTheirs = theirs.reload
  useEffect(() => {
    const id = setInterval(reloadTheirs, REFRESH_MS)
    return () => clearInterval(id)
  }, [reloadTheirs])

  const rows = mine.status === 'ready' ? mine.data.shares : []
  const peers = theirs.status === 'ready' ? (theirs.data?.peers || []) : []
  const cards = useMemo(() => deviceCards(rows, peers), [rows, peers])
  const pendingLeases = mine.status === 'ready' ? mine.data.leases.filter(l => l.state === 'pending') : []
  const labelOf = useCallback((peer) => peers.find(p => p.peer_id === peer)?.name || shortPeer(peer), [peers])

  const tabs = [
    { id: 'mine', label: t('sharing.tabs.mine'), count: mine.status === 'ready' ? rows.length : null, testId: 'sharing-tab-mine' },
    { id: 'theirs', label: t('sharing.tabs.theirs'), count: theirs.status === 'ready' ? peers.reduce((n, p) => n + (p.shares || []).length, 0) : null, testId: 'sharing-tab-theirs' },
  ]

  return (
    <div className="page page--medium p2p-page sharing-page" data-testid="sharing-page">
      <h1 className="dk-sr-only">{t('sharing.title')}</h1>
      <HubHeader
        supporting={t('sharing.supporting')}
        actions={<Button variant="primary" icon="plus" onClick={() => setModal({})} data-testid="sharing-new">{t('sharing.new')}</Button>}
      />
      <P2PTabs />
      <Callout tone="info">{t('sharing.note')}</Callout>
      {cards.length > 0 && <DeviceCards cards={cards} />}
      <div className="sharing-head">
        <Tabs items={tabs} value={tab} onChange={setTab} idPrefix="sharing" label={t('sharing.tabs.label')} testId="sharing-tabs" />
        <Link className="sharing-link" to={P2P_GROUPS_PATH} data-testid="sharing-groups-link">{t('sharing.tabs.groups')}</Link>
      </div>
      {tab === 'mine' && (
        <section role="tabpanel" id="sharing-panel-mine" aria-labelledby="sharing-tab-mine" data-testid="sharing-mine">
          {pendingLeases.length > 0 && (
            <Callout tone="warn" testId="sharing-lease-banner">
              <span className="sharing-banner">
                {t('sharing.mine.pendingLeases', { count: pendingLeases.length })}
                <Button size="sm" onClick={() => setLease(pendingLeases[0])} data-testid="sharing-lease-review">{t('sharing.mine.review')}</Button>
              </span>
            </Callout>
          )}
          {mine.status === 'loading' && <SkeletonRows count={3} />}
          {mine.status === 'error' && <LoadError title={t('sharing.loadFailed')} error={mine.error} onRetry={mine.retry} />}
          {mine.status === 'ready' && rows.length === 0 && (
            <EmptyState
              variant="first-run" icon="share" level={2} testId="sharing-mine-empty"
              title={t('sharing.mine.empty.title')} body={t('sharing.mine.empty.body')}
              actions={<Button variant="primary" icon="plus" onClick={() => setModal({})}>{t('sharing.new')}</Button>}
            />
          )}
          {rows.length > 0 && (
            <MineTable
              rows={rows} leases={mine.data.leases} t={t}
              onEdit={s => setModal({ share: s })} onRevoke={setRevoking}
              onReview={l => setLease(l)}
              onToggle={async (s) => {
                const state = s.state === 'paused' ? 'active' : 'paused'
                try {
                  await p2pSharesApi.update(s.id, { state })
                  addToast?.(t(state === 'paused' ? 'sharing.mine.pausedToast' : 'sharing.mine.resumedToast', { name: s.name }), 'success')
                } catch (err) {
                  addToast?.(t('sharing.modal.failed', { message: err?.message || '' }), 'error')
                }
                mine.reload()
              }}
            />
          )}
        </section>
      )}
      {tab === 'theirs' && (
        <section role="tabpanel" id="sharing-panel-theirs" aria-labelledby="sharing-tab-theirs" data-testid="sharing-theirs">
          <SharedWithMe state={theirs} addToast={addToast} />
        </section>
      )}
      {modal && (
        <ShareModal
          share={modal.share}
          onClose={() => setModal(null)}
          onDone={(s, edited) => {
            addToast?.(t(edited ? 'sharing.modal.save' : 'sharing.modal.create') + ': ' + s.name, 'success')
            setModal(null)
            mine.reload()
          }}
        />
      )}
      {revoking && (
        <RevokeDialog
          share={revoking} onClose={() => setRevoking(null)}
          onDone={() => { addToast?.(t('sharing.revoke.done', { name: revoking.name }), 'success'); setRevoking(null); mine.reload() }}
        />
      )}
      {lease && (
        <WorkerJoinModal
          lease={lease} peerName={labelOf(lease.borrower)} onClose={() => setLease(null)}
          onDone={(decision, peer) => {
            addToast?.(t(`sharing.join.${decision === 'approve' ? 'approved' : decision === 'deny' ? 'denied' : 'revoked'}`, { peer }), 'success')
            setLease(null)
            mine.reload()
          }}
        />
      )}
    </div>
  )
}

// One card for each paired device, with what flows each way.
function DeviceCards({ cards }) {
  const { t } = useTranslation('p2p')
  return (
    <section aria-labelledby="sharing-devices-title" data-testid="sharing-devices">
      <h2 className="p2p-h2" id="sharing-devices-title">{t('sharing.devices.title')}</h2>
      <ul className="sharing-devices">
        {cards.map(c => (
          <li key={c.peer_id} className="sharing-device" data-testid={`sharing-device-${c.peer_id}`}>
            <span className="sharing-device__name">{c.name || shortPeer(c.peer_id)}</span>
            <span className="sharing-device__flows">
              <span data-testid="sharing-device-out"><Icon name="share" /> {t('sharing.devices.out', { count: c.out })}</span>
              <span data-testid="sharing-device-in"><Icon name="download" /> {t('sharing.devices.in', { count: c.in })}</span>
            </span>
            {!c.online && <StatusChip tone="idle" dot>{t('sharing.devices.offline')}</StatusChip>}
            {c.online && c.relayed && <Tag>{t('sharing.devices.relayed')}</Tag>}
          </li>
        ))}
      </ul>
    </section>
  )
}

function audienceText(s, t) {
  const a = s.audience || { mode: 'all' }
  if (a.mode === 'all') return t('sharing.audience.all')
  return t(`sharing.audience.${a.mode}_count`, { count: audienceCount(a) })
}

function MineTable({ rows, leases, t, onEdit, onRevoke, onToggle, onReview }) {
  return (
    <div className="dk-table-wrap">
      <table className="dk-table p2p-table">
        <caption className="dk-sr-only">{t('sharing.mine.title')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('sharing.mine.col.name')}</th>
            <th scope="col" className="dk-hide-phone">{t('sharing.mine.col.audience')}</th>
            <th scope="col" className="dk-hide-phone">{t('sharing.mine.col.access')}</th>
            <th scope="col">{t('sharing.mine.col.state')}</th>
            <th scope="col"><span className="dk-sr-only">{t('sharing.mine.col.actions')}</span></th>
          </tr>
        </thead>
        <tbody>
          {rows.map(s => {
            const mineLeases = leases.filter(l => l.share === s.id)
            return (
              <tr key={s.id} data-testid={`sharing-row-${s.id}`}>
                <td>
                  <span className="sharing-kind"><Icon name={KIND_ICON[s.kind] || 'share'} /> <span className="p2p-cell-title">{s.name}</span></span>
                  <div><Tag>{t(`sharing.kind.${s.kind}.title`)}</Tag>{' '}
                    {s.kind === 'agent' && <span className="sharing-sub">{toolsText(s, t)}</span>}
                  </div>
                </td>
                <td className="dk-hide-phone">{audienceText(s, t)}</td>
                <td className="dk-hide-phone">{t(`sharing.access.${s.access}`)}</td>
                <td>
                  <StatusChip tone={stateTone(s.state)} dot>{t(`sharing.state.${s.state}`)}</StatusChip>
                  {mineLeases.map(l => (
                    <Button key={l.id} size="sm" variant="ghost" onClick={() => onReview(l)} data-testid={`sharing-lease-${l.id}`}>
                      {l.state === 'pending' ? t('sharing.mine.review') : t('sharing.join.active', { peer: shortPeer(l.borrower) })}
                    </Button>
                  ))}
                </td>
                <td className="p2p-cell-actions">
                  <span className="sharing-actions">
                    <Button size="sm" variant="ghost" onClick={() => onToggle(s)} data-testid={`sharing-toggle-${s.id}`}>
                      {t(s.state === 'paused' ? 'sharing.mine.resume' : 'sharing.mine.pause')}
                    </Button>
                    <Button size="sm" onClick={() => onEdit(s)} data-testid={`sharing-edit-${s.id}`}>{t('sharing.mine.edit')}</Button>
                    <Button size="sm" variant="danger-ghost" onClick={() => onRevoke(s)} data-testid={`sharing-revoke-${s.id}`}>{t('sharing.mine.revoke')}</Button>
                  </span>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function toolsText(s, t) {
  let n = 0
  try { n = (typeof s.params === 'string' ? JSON.parse(s.params) : s.params)?.tools?.length || 0 } catch { n = 0 }
  return n === 0 ? t('sharing.mine.noTools') : t('sharing.mine.tools', { count: n })
}

function RevokeDialog({ share, onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const revoke = async () => {
    setBusy(true); setError('')
    try {
      await p2pSharesApi.revoke(share.id)
      onDone()
    } catch (err) {
      setError(t('sharing.modal.failed', { message: err?.message || '' }))
      setBusy(false)
    }
  }
  return (
    <Dialog
      role="alertdialog" title={t('sharing.revoke.title', { name: share.name })} onClose={onClose} pending={busy}
      closeLabel={t('sharing.modal.close')} labelId="sharing-revoke-title" testId="sharing-revoke-dialog"
      foot={(
        <>
          <Button onClick={onClose} disabled={busy} data-autofocus>{t('sharing.modal.cancel')}</Button>
          <Button variant="danger" busy={busy} onClick={revoke} data-testid="sharing-revoke-confirm">{t('sharing.revoke.confirm')}</Button>
        </>
      )}
    >
      <p className="p2p-revoke__text">{t('sharing.revoke.body')}</p>
      {error && <Callout tone="error" role="alert" testId="sharing-revoke-error">{error}</Callout>}
    </Dialog>
  )
}

// "Shared with me": the catalogs of the paired instances. A peer that does not
// answer is listed as not reachable; a mounted share of it stays readable
// from the cache.
function SharedWithMe({ state, addToast }) {
  const { t } = useTranslation('p2p')
  const [busy, setBusy] = useState('')
  const peers = state.status === 'ready' ? (state.data?.peers || []) : []
  const lent = state.status === 'ready' ? (state.data?.lent || []) : []
  const visible = peers.filter(p => (p.shares || []).length > 0 || !p.online)
  const act = async (key, run, ok) => {
    setBusy(key)
    try {
      await run()
      if (ok) addToast?.(ok, 'success')
    } catch (err) {
      addToast?.(t('sharing.modal.failed', { message: err?.message || '' }), 'error')
    }
    setBusy('')
    state.reload()
  }
  return (
    <>
      {state.status === 'loading' && <SkeletonRows count={3} />}
      {state.status === 'error' && <LoadError title={t('sharing.loadFailed')} error={state.error} onRetry={state.retry} />}
      {state.status === 'ready' && visible.length === 0 && (
        <EmptyState variant="first-run" icon="download" level={2} testId="sharing-theirs-empty" title={t('sharing.theirs.empty.title')} body={t('sharing.theirs.empty.body')} />
      )}
      {visible.map(peer => (
        <div key={peer.peer_id} className="sharing-peer" data-testid={`sharing-peer-${peer.peer_id}`}>
          <div className="sharing-peer__head">
            <h2 className="p2p-h2">{peer.name || shortPeer(peer.peer_id)}</h2>
            <span className="p2p-cell-sub dk-mono" title={peer.peer_id}>{shortPeer(peer.peer_id)}</span>
            {!peer.online && <StatusChip tone="idle" dot>{t('sharing.theirs.offline')}</StatusChip>}
            {peer.relayed && <Tag title={t('sharing.theirs.relayed')}>{t('sharing.devices.relayed')}</Tag>}
          </div>
          {(peer.shares || []).length === 0 && <p className="sharing-note">{t('sharing.theirs.noShares')}</p>}
          <ul className="sharing-list">
            {(peer.shares || []).map(s => {
              const l = lent.find(x => x.peer === peer.peer_id && x.share === s.id)
              return (
                <li key={s.id} className="sharing-item" data-testid={`sharing-in-${s.id}`}>
                  <div className="sharing-item__main">
                    <span className="sharing-kind"><Icon name={KIND_ICON[s.kind] || 'share'} /> <span className="sharing-item__title">{s.name}</span> <Tag>{t(`sharing.kind.${s.kind}.title`)}</Tag></span>
                    {s.summary && <span className="sharing-sub">{s.summary}</span>}
                    {s.kind === 'agent' && <span className="sharing-sub">{exposedTools(s).length ? t('sharing.mine.tools', { count: exposedTools(s).length }) : t('sharing.mine.noTools')}</span>}
                    {s.kind === 'collection' && s.meta?.documents != null && <span className="sharing-sub">{t('sharing.theirs.documents', { count: s.meta.documents })}</span>}
                    {l && <StatusChip tone={l.state === 'active' ? 'ok' : 'warn'} dot>{t(`sharing.theirs.lentState.${l.state}`)}</StatusChip>}
                  </div>
                  <span className="sharing-actions">
                    {(s.kind === 'folder' || s.kind === 'collection') && (
                      <>
                        {s.mounted && (
                          <Button size="sm" variant="ghost" disabled={busy !== ''} onClick={() => act(s.ref, () => p2pSharesApi.clearCache(peer.peer_id, s.id), t('sharing.theirs.cacheToast', { name: s.name }))} data-testid={`sharing-cache-${s.id}`}>{t('sharing.theirs.clearCache')}</Button>
                        )}
                        <Button
                          size="sm" variant={s.mounted ? 'danger-ghost' : 'secondary'} busy={busy === s.ref} disabled={busy !== ''}
                          onClick={() => act(s.ref, () => (s.mounted ? p2pSharesApi.unmount(peer.peer_id, s.id) : p2pSharesApi.mount(peer.peer_id, s.id)), t(s.mounted ? 'sharing.theirs.unmountedToast' : 'sharing.theirs.mountedToast', { name: s.name }))}
                          data-testid={`sharing-mount-${s.id}`}
                        >
                          {t(s.mounted ? 'sharing.theirs.unmount' : 'sharing.theirs.mount')}
                        </Button>
                      </>
                    )}
                    {s.kind === 'agent' && (
                      <Button size="sm" to={`/app/agents/remote/${encodeURIComponent(peer.peer_id)}/${encodeURIComponent(s.id)}`} data-testid={`sharing-chat-${s.id}`}>{t('sharing.theirs.chat')}</Button>
                    )}
                    {s.kind === 'worker' && (
                      <Button
                        size="sm" variant={s.borrowed ? 'danger-ghost' : 'secondary'} busy={busy === s.ref} disabled={busy !== ''}
                        onClick={() => act(s.ref, () => (s.borrowed ? p2pSharesApi.unborrow(peer.peer_id, s.id) : p2pSharesApi.borrow(peer.peer_id, s.id)), t(s.borrowed ? 'sharing.theirs.unborrowedToast' : 'sharing.theirs.borrowedToast', { name: s.name }))}
                        data-testid={`sharing-borrow-${s.id}`}
                      >
                        {t(s.borrowed ? 'sharing.theirs.stopWorker' : 'sharing.theirs.useWorker')}
                      </Button>
                    )}
                  </span>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
    </>
  )
}
