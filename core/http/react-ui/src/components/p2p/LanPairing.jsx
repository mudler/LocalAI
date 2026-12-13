/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config */
import { createContext, Suspense, useContext, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router-dom'
import { useViewAs } from '../../contexts/ViewAsContext'
import { p2pNetApi } from '../../utils/api'
import { basePath } from '../../utils/basePath'
import Dialog from '../Dialog'
import { Button, Callout, StatusChip, Switch } from '../ui'
import { P2P_PATH, P2P_SETTINGS_PATH } from './P2PTabs'
import { challenges, sameChallenge } from './lanChallenges'
import './lanPairing.css'

const Lan = createContext(null)

function readPreference(key) {
  try { return localStorage.getItem(key) !== 'off' } catch { return true }
}

// One poll for the shell and Network settings. Muting prompts leaves manual
// review available in settings, without polling elsewhere in the app.
export function LanPairingProvider({ adminId, children }) {
  const { active } = useViewAs()
  const { pathname } = useLocation()
  const settings = pathname === P2P_SETTINGS_PATH
  const key = `localai-lan-prompts:${basePath}:${adminId}`
  const [prompts, setPrompts] = useState(() => readPreference(key))
  const [selected, select] = useState(null)
  const [snapshot, setSnapshot] = useState(null)
  const [revision, refresh] = useState(0)
  const dismissed = useRef(new Set())
  const enabled = Boolean(adminId && !active)
  const polling = enabled && (prompts || settings || Boolean(selected))

  function changePrompts(value) {
    setPrompts(value)
    try { localStorage.setItem(key, value ? 'on' : 'off') } catch { /* session only */ }
  }

  useEffect(() => {
    const sync = event => { if (event.key === key) setPrompts(readPreference(key)) }
    window.addEventListener('storage', sync)
    return () => window.removeEventListener('storage', sync)
  }, [key])

  useEffect(() => {
    if (!polling) return
    const controller = new AbortController()
    let timer
    async function poll() {
      let delay = settings ? 3000 : 30000
      try {
        const data = await p2pNetApi.lan(controller.signal)
        if (controller.signal.aborted) return
        const peers = challenges(data)
        setSnapshot(data.enabled ? { name: data.name, peers } : null)
        if (data.enabled) delay = peers.length ? 2000 : 5000
        if (!data.enabled) select(null)
        else if (prompts && !document.hidden && !document.querySelector('[aria-modal="true"]')) {
          const next = peers.find(p => !p.approved && !dismissed.current.has(p.session_id))
          if (next) select(current => current || next)
        }
      } catch {
        if (controller.signal.aborted) return
        setSnapshot({ error: true, peers: [] })
        select(null)
      }
      timer = setTimeout(poll, delay)
    }
    poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [polling, prompts, settings, revision])

  function close() {
    dismissed.current.add(selected.session_id)
    select(null)
  }

  const value = enabled && snapshot ? { ...snapshot, select, prompts, changePrompts } : null
  return (
    <Lan.Provider value={value}>
      {children}
      {value && selected && (
        <Suspense fallback={null}>
          <PairDialog peer={selected} current={value.peers.find(p => sameChallenge(p, selected))}
            close={close} reload={() => refresh(n => n + 1)} />
        </Suspense>
      )}
    </Lan.Provider>
  )
}

function PromptSwitch() {
  const { t } = useTranslation('p2psettings')
  const { prompts, changePrompts } = useContext(Lan)
  const label = t('lan.prompts')
  return (
    <div className="hstack hstack--between">
      <span className="text-note">{label}</span>
      <Switch label={label} checked={prompts} onChange={changePrompts} />
    </div>
  )
}

export function LanSection() {
  const { t } = useTranslation(['p2psettings', 'p2p'])
  const lan = useContext(Lan)
  if (!lan) return null
  if (lan.error) return <Callout tone="warn">{t('lan.failed')}</Callout>
  return (
    <div className="p2ps-edit" data-testid="lan-settings">
      <div className="p2ps-head">
        <h3 className="st-row__label">{t('lan.local', { name: lan.name })}</h3>
        <Button size="sm" to={P2P_PATH}>{t('p2p:tabs.devices')}</Button>
      </div>
      <PromptSwitch />
      {lan.peers.map(peer => (
        <div className="p2ps-head" key={peer.session_id}>
          <bdi className="lan-peer">{peer.name || peer.peer_id} {peer.version}</bdi>
          {peer.approved ? <StatusChip tone="idle">{t('lan.wait')}</StatusChip>
            : <Button size="sm" onClick={() => lan.select(peer)}>{t('lan.review')}</Button>}
        </div>
      ))}
    </div>
  )
}

function PairDialog({ peer, current, close, reload }) {
  const { t } = useTranslation(['p2psettings', 'p2p'])
  const { name } = useContext(Lan)
  const [busy, setBusy] = useState(false)
  const [approved, setApproved] = useState(false)
  const [failed, setFailed] = useState(false)
  const waiting = approved || current?.approved

  async function decide(approve) {
    setBusy(true)
    setFailed(false)
    try {
      await p2pNetApi.decideLan(peer.peer_id, peer.session_id, approve)
      if (approve) setApproved(true)
      else close()
    } catch {
      setFailed(true)
    } finally {
      setBusy(false)
      reload()
    }
  }

  return (
    <Dialog
      title={t('lan.found', { name: peer.name || peer.peer_id })}
      description={t('lan.local', { name })}
      className="lan-dialog" labelId="lan-pair-title" testId="lan-pair"
      pending={busy} onClose={close} closeLabel={t('actions.close')}
      foot={current && !waiting ? (
        <>
          <Button data-autofocus disabled={busy} onClick={() => decide(false)}>{t('lan.reject')}</Button>
          <Button variant="primary" disabled={busy} onClick={() => decide(true)}>{t('lan.approve')}</Button>
        </>
      ) : <Button data-autofocus onClick={close}>{t('actions.close')}</Button>}
    >
      <div className="stack">
        <code className="text-note">{peer.peer_id} {peer.version}</code>
        {current ? (
          <>
            <p className="text-note">{t('lan.compare')}</p>
            <strong className="lan-words" dir="ltr" translate="no">{peer.words.join(' ')}</strong>
            {waiting && <Callout role="status">{t('lan.wait')}</Callout>}
          </>
        ) : (
          <Callout actions={<Button size="sm" to={P2P_PATH} onClick={close}>{t('p2p:tabs.devices')}</Button>}>
            {t('lan.ended')}
          </Callout>
        )}
        {failed && <Callout role="alert" tone="error">{t('lan.failed')}</Callout>}
        <PromptSwitch />
      </div>
    </Dialog>
  )
}
