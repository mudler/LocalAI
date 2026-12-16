// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { p2pAgentsApi, p2pNetApi } from '../../utils/api'
import { remoteAgentPath, shareRequest, sharesOfAgent, shareScope, togglePeer } from '../../utils/remoteAgents'
import { shortPeer } from '../../utils/p2p'
import { Button, Callout, LoadingSpinner } from '../ui'
import Dialog from '../Dialog'
import Icon from '../Icon'
import { Chip } from './AgentBits'
import './remoteagents.css'

// An agent of a paired instance: the badge names the instance that owns it.
// Chat opens the remote chat, which runs on the owner with its own model.
export function RemoteAgentRow({ agent, navigate }) {
  const { t } = useTranslation('agents')
  return (
    <li className="ag-row" data-agent={agent.name} data-remote="true">
      <span className="ag-tile" aria-hidden="true"><Icon name="robot" /></span>
      <div className="ag-row__main">
        <Link className="ag-row__name" to={remoteAgentPath(agent)}>{agent.name}</Link>
        {agent.description && <span className="ag-row__desc">{agent.description}</span>}
        <span className="ag-meta">
          <Chip icon="share" testId="agent-remote-badge" title={t('remote.badgeHint')}>{t('remote.badge', { instance: agent.instance || shortPeer(agent.peer_id) })}</Chip>
        </span>
      </div>
      <div className="ag-row__end">
        <Button size="sm" icon="chat" className="ag-row__chat" onClick={() => navigate(remoteAgentPath(agent))}>{t('actions.chat')}</Button>
      </div>
    </li>
  )
}

// The admin's Share with paired peers dialog: share the agent with every
// paired peer or with the ones picked, or stop sharing it.
export function AgentPeerShareDialog({ agent, close, addToast }) {
  const { t } = useTranslation(['agents', 'common'])
  const [state, setState] = useState({ phase: 'loading', shares: [], peers: [], error: null })
  const [picked, setPicked] = useState([])
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const [shares, devices] = await Promise.all([p2pAgentsApi.shares(), p2pNetApi.devices().catch(() => ({ devices: [] }))])
      const peers = (devices.devices || []).filter(d => d.peer_id && !d.revoked_at)
      setState({ phase: 'ready', shares: sharesOfAgent(shares, agent.id), peers, error: null })
    } catch (error) {
      setState({ phase: 'error', shares: [], peers: [], error })
    }
  }, [agent.id])
  useEffect(() => { load() }, [load])

  const act = async (fn, done) => {
    setBusy(true)
    try {
      await fn()
      addToast?.(done, 'success')
      await load()
    } catch (err) {
      addToast?.(t('peerShare.failed', { message: err.message }), 'error')
    } finally {
      setBusy(false)
    }
  }
  const share = () => act(() => p2pAgentsApi.share(shareRequest(agent, picked)), t('peerShare.shared', { name: agent.name }))
  const unshare = (s) => act(() => p2pAgentsApi.unshare(s.id), t('peerShare.unshared', { name: agent.name }))

  const peerName = (id) => state.peers.find(p => p.peer_id === id)?.label || shortPeer(id)

  return (
    <Dialog
      title={t('peerShare.title', { name: agent.name })}
      description={t('peerShare.description')}
      onClose={close}
      pending={busy}
      closeLabel={t('common:actions.close', 'Close')}
      testId="agent-peer-share"
      foot={(
        <>
          <Button variant="ghost" onClick={close} disabled={busy}>{t('peerShare.done')}</Button>
          {state.phase === 'ready' && <Button variant="primary" icon="share" onClick={share} disabled={busy} data-testid="agent-peer-share-go">{picked.length ? t('peerShare.shareSome') : t('peerShare.shareAll')}</Button>}
        </>
      )}
    >
      {state.phase === 'loading' && <LoadingSpinner />}
      {state.phase === 'error' && <Callout tone="error">{t('peerShare.loadFailed', { message: state.error?.message || '' })}</Callout>}
      {state.phase === 'ready' && (
        <div className="ag-peer-share">
          {state.shares.length > 0 && (
            <ul className="ag-peer-share__list" data-testid="agent-peer-shares">
              {state.shares.map(s => (
                <li key={s.id} className="ag-peer-share__item">
                  <span>{shareScope(s) === 'all' ? t('peerShare.withAll') : t('peerShare.withSome', { peers: s.peers.map(peerName).join(', ') })}</span>
                  <Button size="sm" variant="danger-ghost" onClick={() => unshare(s)} disabled={busy}>{t('peerShare.stop')}</Button>
                </li>
              ))}
            </ul>
          )}
          <p className="ag-note">{t('peerShare.pick')}</p>
          {state.peers.length === 0 ? (
            <p className="ag-muted">{t('peerShare.noPeers')}</p>
          ) : (
            <ul className="ag-peer-share__list">
              {state.peers.map(p => (
                <li key={p.peer_id}>
                  <label className="ag-peer-share__item">
                    <input type="checkbox" className="dk-check" checked={picked.includes(p.peer_id)} onChange={() => setPicked(prev => togglePeer(prev, p.peer_id))} />
                    <span>{p.label || shortPeer(p.peer_id)}</span>
                  </label>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </Dialog>
  )
}
