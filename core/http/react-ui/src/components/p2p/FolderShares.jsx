/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../Dialog'
import { Button, Callout, EmptyState, LoadError, SkeletonRows, StatusChip, Tag, useLoad } from '../ui'
import { p2pSharesApi } from '../../utils/api'
import { shortPeer } from '../../utils/p2p'
import './p2p.css'

// How often "Shared with you" asks the paired instances again.
const REFRESH_MS = 15_000

// Read-only folder shares between paired instances. Two sections, both under
// Cluster -> Sharing and both shown only in mode "Connect and share":
//   - FolderShares: the folders this instance offers (list, share, revoke).
//   - SharedWithYou: the folders that paired instances offer this one, which
//     can be mounted in Files and read there, read-only.
export default function FolderShares({ addToast }) {
  return (
    <>
      <OwnShares addToast={addToast} />
      <SharedWithYou addToast={addToast} />
    </>
  )
}

function OwnShares({ addToast }) {
  const { t } = useTranslation('p2p')
  const shares = useLoad(() => p2pSharesApi.list(), [])
  const [adding, setAdding] = useState(false)
  const [revoking, setRevoking] = useState(null)
  const rows = shares.status === 'ready' ? (shares.data?.shares || []) : []
  return (
    <section className="p2p-section" aria-labelledby="p2p-folders-title" data-testid="p2p-folders">
      <div className="p2p-section__head">
        <h2 className="p2p-h2" id="p2p-folders-title">{t('folders.title')} <span className="p2p-count dk-mono">{rows.length}</span></h2>
        <p className="p2p-section__note">{t('folders.note')}</p>
        <Button size="sm" icon="folder" onClick={() => setAdding(true)} data-testid="p2p-folder-add">{t('folders.add')}</Button>
      </div>
      {shares.status === 'loading' && <SkeletonRows count={2} />}
      {shares.status === 'error' && <LoadError title={t('folders.loadFailed')} error={shares.error} onRetry={shares.retry} />}
      {shares.status === 'ready' && rows.length === 0 && (
        <EmptyState
          variant="first-run" icon="folder" level={3} testId="p2p-folders-empty"
          title={t('folders.empty.title')} body={t('folders.empty.body')}
          actions={<Button icon="folder" onClick={() => setAdding(true)}>{t('folders.add')}</Button>}
        />
      )}
      {rows.length > 0 && (
        <div className="dk-table-wrap">
          <table className="dk-table p2p-table">
            <caption className="dk-sr-only">{t('folders.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('folders.col.name')}</th>
                <th scope="col" className="dk-hide-phone">{t('folders.col.path')}</th>
                <th scope="col" className="dk-hide-phone">{t('folders.col.audience')}</th>
                <th scope="col"><span className="dk-sr-only">{t('invites.col.actions')}</span></th>
              </tr>
            </thead>
            <tbody>
              {rows.map(s => (
                <tr key={s.id} data-testid={`p2p-folder-${s.id}`}>
                  <td><span className="p2p-cell-title">{s.name}</span></td>
                  <td className="dk-hide-phone dk-mono">{s.path}</td>
                  <td className="dk-hide-phone">{audience(s, t)}</td>
                  <td className="p2p-cell-actions">
                    <Button size="sm" variant="danger-ghost" onClick={() => setRevoking(s)} data-testid={`p2p-folder-revoke-${s.id}`}>{t('folders.revoke.action')}</Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {adding && (
        <AddFolderDialog
          onClose={() => setAdding(false)}
          onDone={(s) => { addToast?.(t('folders.form.created', { name: s.name }), 'success'); setAdding(false); shares.reload() }}
        />
      )}
      {revoking && (
        <RevokeFolderDialog
          share={revoking}
          onClose={() => setRevoking(null)}
          onDone={() => { addToast?.(t('folders.revoke.done', { name: revoking.name }), 'success'); setRevoking(null); shares.reload() }}
        />
      )}
    </section>
  )
}

// Who a share is offered to: every paired instance, or the ones it names.
function audience(share, t) {
  const peers = share.peers || []
  return peers.length === 0 ? t('folders.audience.all') : t('folders.audience.some', { count: peers.length })
}

function AddFolderDialog({ onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const [name, setName] = useState('')
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const ready = name.trim() !== '' && path.trim() !== ''
  const create = async () => {
    setBusy(true); setError('')
    try {
      const share = await p2pSharesApi.create({ name: name.trim(), path: path.trim(), access: 'read' })
      onDone(share)
    } catch (err) {
      setError(t('folders.failed', { message: err?.message || '' }))
      setBusy(false)
    }
  }
  return (
    <Dialog
      title={t('folders.form.title')} onClose={onClose} pending={busy}
      closeLabel={t('share.close')} labelId="p2p-folder-add-title" testId="p2p-folder-dialog"
      foot={(
        <>
          <Button onClick={onClose} disabled={busy}>{t('share.cancel')}</Button>
          <Button variant="primary" busy={busy} disabled={!ready} onClick={create} data-testid="p2p-folder-create">{t('folders.form.create')}</Button>
        </>
      )}
    >
      <div className="p2p-form">
        <div className="dk-field">
          <label className="dk-label" htmlFor="p2p-folder-name">{t('folders.form.name')}</label>
          <input
            id="p2p-folder-name" className="dk-input" autoComplete="off" maxLength={64} data-autofocus
            value={name} placeholder={t('folders.form.namePlaceholder')} onChange={e => setName(e.target.value)} data-testid="p2p-folder-name"
          />
        </div>
        <div className="dk-field">
          <label className="dk-label" htmlFor="p2p-folder-path">{t('folders.form.path')}</label>
          <input
            id="p2p-folder-path" className="dk-input dk-mono" autoComplete="off" spellCheck={false}
            value={path} placeholder={t('folders.form.pathPlaceholder')} onChange={e => setPath(e.target.value)}
            aria-describedby="p2p-folder-path-hint" data-testid="p2p-folder-path"
          />
          <p className="dk-hint" id="p2p-folder-path-hint">{t('folders.form.pathHint')}</p>
        </div>
        {error && <Callout tone="error" role="alert" testId="p2p-folder-error">{error}</Callout>}
      </div>
    </Dialog>
  )
}

function RevokeFolderDialog({ share, onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const revoke = async () => {
    setBusy(true); setError('')
    try {
      await p2pSharesApi.revoke(share.id)
      onDone()
    } catch (err) {
      setError(t('folders.failed', { message: err?.message || '' }))
      setBusy(false)
    }
  }
  return (
    <Dialog
      role="alertdialog" title={t('folders.revoke.title', { name: share.name })} onClose={onClose} pending={busy}
      closeLabel={t('share.close')} labelId="p2p-folder-revoke-title" testId="p2p-folder-revoke-dialog"
      foot={(
        <>
          <Button onClick={onClose} disabled={busy} data-autofocus>{t('share.cancel')}</Button>
          <Button variant="danger" busy={busy} onClick={revoke} data-testid="p2p-folder-revoke-confirm">{t('folders.revoke.confirm')}</Button>
        </>
      )}
    >
      <p className="p2p-revoke__text">{t('folders.revoke.body')}</p>
      {error && <Callout tone="error" role="alert" testId="p2p-folder-revoke-error">{error}</Callout>}
    </Dialog>
  )
}

// "Shared with you": the folders that paired instances offer. A peer that does
// not answer is listed as offline, and a mounted share of it stays readable
// from the cache.
function SharedWithYou({ addToast }) {
  const { t } = useTranslation('p2p')
  const remote = useLoad(() => p2pSharesApi.remote(), [])
  const [busy, setBusy] = useState('')
  const reload = remote.reload
  useEffect(() => {
    const id = setInterval(reload, REFRESH_MS)
    return () => clearInterval(id)
  }, [reload])
  const peers = remote.status === 'ready' ? (remote.data?.peers || []) : []
  const offering = peers.filter(p => (p.shares || []).length > 0 || !p.online)
  const toggle = useCallback(async (peer, share) => {
    setBusy(share.ref)
    try {
      if (share.mounted) {
        await p2pSharesApi.unmount(peer.peer_id, share.id)
        addToast?.(t('folders.remote.unmountedToast', { name: share.name }), 'success')
      } else {
        await p2pSharesApi.mount(peer.peer_id, share.id)
        addToast?.(t('folders.remote.mountedToast', { name: share.name }), 'success')
      }
    } catch (err) {
      addToast?.(t('folders.failed', { message: err?.message || '' }), 'error')
    }
    setBusy('')
    reload()
  }, [addToast, reload, t])
  return (
    <section className="p2p-section" aria-labelledby="p2p-remote-title" data-testid="p2p-remote-shares">
      <div className="p2p-section__head">
        <h2 className="p2p-h2" id="p2p-remote-title">{t('folders.remote.title')}</h2>
        <p className="p2p-section__note">{t('folders.remote.note')}</p>
      </div>
      {remote.status === 'loading' && <SkeletonRows count={2} />}
      {remote.status === 'error' && <LoadError title={t('folders.loadFailed')} error={remote.error} onRetry={remote.retry} />}
      {remote.status === 'ready' && offering.length === 0 && (
        <EmptyState variant="first-run" icon="folder" level={3} testId="p2p-remote-empty" title={t('folders.remote.empty.title')} body={t('folders.remote.empty.body')} />
      )}
      {offering.map(peer => (
        <div key={peer.peer_id} className="dk-table-wrap" data-testid={`p2p-remote-peer-${peer.peer_id}`}>
          <table className="dk-table p2p-table">
            <caption className="p2p-cell-title">
              {peer.name || shortPeer(peer.peer_id)} <span className="p2p-cell-sub dk-mono" title={peer.peer_id}>{shortPeer(peer.peer_id)}</span>
              {!peer.online && <StatusChip tone="idle" dot>{t('folders.remote.offline')}</StatusChip>}
              {peer.relayed && <Tag title={t('folders.remote.relayed')}>{t('folders.remote.relayed')}</Tag>}
            </caption>
            <tbody>
              {(peer.shares || []).length === 0 && (
                <tr><td><span className="p2p-cell-sub">{t('folders.remote.noShares')}</span></td></tr>
              )}
              {(peer.shares || []).map(share => (
                <tr key={share.id} data-testid={`p2p-remote-share-${share.id}`}>
                  <td><span className="p2p-cell-title">{share.name}</span></td>
                  <td className="dk-hide-phone">{share.mounted && <StatusChip tone="ok" dot>{t('folders.remote.mounted')}</StatusChip>}</td>
                  <td className="p2p-cell-actions">
                    <Button
                      size="sm" variant={share.mounted ? 'danger-ghost' : 'secondary'} busy={busy === share.ref} disabled={busy !== ''}
                      onClick={() => toggle(peer, share)} data-testid={`p2p-remote-toggle-${share.id}`}
                    >
                      {t(share.mounted ? 'folders.remote.unmount' : 'folders.remote.mount')}
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ))}
    </section>
  )
}
