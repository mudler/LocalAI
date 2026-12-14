// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- this config does not count JSX references */
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../context/AuthContext'
import { useUserMap } from '../../hooks/useUserMap'
import { chatAgentsApi, fileToBase64 } from '../../utils/api.js'
import Button from '../ui/Button'
import { newOperationId } from '../catalog/catalogState.js'
import { recoveryErrorKey } from './recoveryState.js'

const maxAddons = 64
const maxArchive = 64 * 1024 * 1024

function download(archive) {
  if (!archive) throw new Error()
  // Avoid allocating an array of individual characters for large archives.
  const binary = atob(archive)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i)
  const link = document.createElement('a')
  link.download = 'localai-addons.bin'
  link.href = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }))
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}

function PackageInfo({ item, t, children }) {
  return (
    <div className="ao-wrap">
      <label>{children}<strong>{item.id}</strong> {item.version} {item.format && `· ${t('manage.dataFormat')} ${item.format}`}</label>
      {!!item.dependencies?.length && <div className="ao-quiet">{t('portable.requires')} {item.dependencies.join(', ')}</div>}
      {!!item.omissions?.length && <div className="ao-quiet">{t('portable.omitted')} {item.omissions.join(', ')}</div>}
      {item.unsupported && <div className="ao-entry__note" data-tone="error">{item.unsupported}</div>}
    </div>
  )
}

// The operator may know an ID outside the visible directory. Suggestions
// never grant access or replace the destination's policy check.
function UserChoices({ list }) {
  const users = useUserMap()
  const { authEnabled } = useAuth()
  return (
    <datalist id={list}>
      {!authEnabled && <option value="local-owner" />}
      {Object.entries(users).map(([id, user]) => <option key={id} value={id}>{user.name}</option>)}
    </datalist>
  )
}

function AgentChoices({ list }) {
  const [agents, setAgents] = useState([])
  useEffect(() => {
    let live = true
    function load() {
      chatAgentsApi.list().then(data => {
        if (live) setAgents(data.agents || [])
      }).catch(() => { if (live) setAgents([]) })
    }
    load()
    // Import opens in another tab to keep the archive and mappings here.
    window.addEventListener('focus', load)
    return () => { live = false; window.removeEventListener('focus', load) }
  }, [])
  return (
    <datalist id={list}>
      {agents.map(agent => <option key={agent.id} value={agent.id}>{agent.name}</option>)}
    </datalist>
  )
}

function Handoff({ pending, resume, t }) {
  const [stopped, setStopped] = useState(false)
  return (
    <div className="ao-recovery__scope">
      <strong className="ao-wrap">{t('portable.paused')} {pending.paused.join(', ')}</strong>
      {pending.blockers?.map((message, i) => (
        <div key={i} className="ao-entry__note ao-wrap" data-tone="error" role="alert">{message}</div>
      ))}
      <label><input className="dk-check" type="checkbox" checked={stopped} onChange={e => setStopped(e.target.checked)} />{t('portable.stopped')}</label>
      <Button size="sm" disabled={!stopped} onClick={() => resume(pending.restore_id)}>{t('portable.resume')}</Button>
    </div>
  )
}

export default function PortableRecovery({ api, addonId, refresh }) {
  const { t } = useTranslation('addons')
  const listId = useId()
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [inventory, setInventory] = useState([])
  const [pending, setPending] = useState([])
  const [ids, setIds] = useState([])
  const [importing, setImporting] = useState(false)
  const [file, setFile] = useState(null)
  const [passphrase, setPassphrase] = useState('')
  const [preview, setPreview] = useState(null)
  const [mapping, setMapping] = useState({ users: {}, agents: {} })
  const [replace, setReplace] = useState(false)
  const [resultNotice, setResultNotice] = useState(null)

  function clearPreview() {
    setPreview(null)
    setMapping({ users: {}, agents: {} })
    setReplace(false)
  }

  function reset(mode) {
    setImporting(mode)
    setFile(null)
    setPassphrase('')
    setResultNotice(null)
    setError('')
    clearPreview()
  }

  async function run(action, task) {
    setBusy(action)
    setError('')
    try {
      await task(body => api.recovery.portable(action, { ...body, operationId: newOperationId() }))
    } catch (e) {
      setError(t(`recovery.errors.${recoveryErrorKey(e)}`))
    } finally {
      setBusy('')
    }
  }

  function toggle() {
    reset(false)
    setOpen(!open)
    if (open) return
    setInventory([])
    setIds([])
    setPending([])
    run('inventory', async send => {
      const installed = await api.installed()
      const addons = []
      const handoffs = new Map()
      for (let i = 0; i < installed.length; i += maxAddons) {
        const result = await send({ ids: installed.slice(i, i + maxAddons).map(a => a.id) })
        addons.push(...(result.addons || []))
        for (const item of result.handoffs || []) {
          if (item.paused?.length) handoffs.set(item.restore_id, item)
        }
      }
      setInventory(addons)
      setPending([...handoffs.values()])
      if (addons.some(a => a.id === addonId && !a.unsupported)) setIds([addonId])
    })
  }

  function resume(restore_id) {
    run('handoff', async send => {
      const { paused, blockers } = await send({ restore_id, source_stopped: true })
      // A token that needs renewed authorization leaves this handoff pending.
      if (paused?.length || blockers?.length) {
        setPending(current => current.map(item => item.restore_id === restore_id
          ? { ...item, paused: paused?.length ? paused : item.paused, blockers }
          : item))
        return
      }
      setPending(current => current.filter(p => p.restore_id !== restore_id))
      refresh()
    })
  }

  function exportFile() {
    run('export', async send => {
      const { archive, omissions } = await send({ ids, passphrase })
      download(archive)
      setResultNotice({ omissions })
      setPassphrase('')
      refresh()
    })
  }

  function inspect() {
    setReplace(false)
    setPreview(null)
    run('preview', async send => {
      const result = await send({ archive: await fileToBase64(file), passphrase, ...mapping })
      setPreview(result)
    })
  }

  function restore() {
    run('restore', async send => {
      const result = await send({ archive: await fileToBase64(file), passphrase, ...mapping, replace, restore_id: preview.restore_id })
      if (result.paused?.length) setPending(current => [...current.filter(p => p.restore_id !== result.restore_id), result])
      reset(false)
      setResultNotice({ omissions: result.omissions })
      refresh()
    })
  }

  const tooLarge = file?.size > maxArchive
  // The host distinguishes required mappings from optional omissions.
  // Any edit invalidates its decision and the operator's previous consent.
  const canRestore = preview?.restore_id && !preview.blockers?.length
    && !preview.addons?.some(a => a.unsupported) && (!preview.conflicts?.length || replace)

  function changeMapping(kind, id, value) {
    const next = { ...mapping[kind], [id]: value }
    if (!value) delete next[id]
    setMapping({ ...mapping, [kind]: next })
    setPreview({ ...preview, restore_id: '', blockers: [], conflicts: [], omissions: [], paused: [] })
    setReplace(false)
  }

  return (
    <div className="ao-recovery">
      <div className="ao-recovery__bar">
        <Button size="sm" icon="lock" aria-expanded={open} busy={busy === 'inventory'} disabled={!!busy} onClick={toggle}>{t('portable.title')}</Button>
      </div>
      {open && (
        <fieldset className="ao-portable" disabled={!!busy} aria-label={t('portable.title')}>
          {resultNotice && (
            <div className="ao-wrap" role="status">
              <strong>{t('recovery.done')}</strong>
              {!!resultNotice.omissions?.length && <div>{t('portable.omitted')} {resultNotice.omissions.join(', ')}</div>}
            </div>
          )}
          {pending.map(item => <Handoff key={item.restore_id} pending={item} resume={resume} t={t} />)}
          <div className="ao-recovery__bar">
            {[false, true].map(mode => (
              <Button key={String(mode)} size="sm" aria-pressed={mode === importing} variant={mode === importing ? 'secondary' : 'ghost'}
                onClick={() => { if (mode !== importing) reset(mode) }}>{t(mode ? 'portable.import' : 'portable.export')}</Button>
            ))}
          </div>
          {importing ? (
            <label className="ao-recovery__typed">{t('portable.file')}
              <input type="file" onChange={e => { setFile(e.target.files[0]); clearPreview() }} />
              {tooLarge && <span role="alert">{t('portable.limit')}</span>}
            </label>
          ) : (
            <>
              <p className="ao-quiet">{t('portable.scope')}</p>
              <div className="ao-recovery__scope">
                {inventory.map(item => (
                  <PackageInfo key={item.id} item={item} t={t}>
                    <input type="checkbox" className="dk-check" checked={ids.includes(item.id)} disabled={!!item.unsupported || (ids.length >= maxAddons && !ids.includes(item.id))}
                      onChange={e => setIds(e.target.checked ? [...ids, item.id] : ids.filter(id => id !== item.id))} />
                  </PackageInfo>
                ))}
              </div>
            </>
          )}
          <label className="ao-recovery__typed">{t('portable.password')}
            <input className="dk-input" type="password" autoComplete="new-password" value={passphrase}
              onChange={e => { setPassphrase(e.target.value); clearPreview() }} />
          </label>
          {preview && (
            <>
              {preview.addons?.map(item => <PackageInfo key={item.id} item={item} t={t} />)}
              {!!preview.omissions?.length && <div className="ao-wrap">{t('portable.omitted')} {preview.omissions.join(', ')}</div>}
              {!!preview.users?.length && <UserChoices list={listId + 'users'} />}
              {!!preview.agents?.length && <AgentChoices list={listId + 'agents'} />}
              {['users', 'agents'].map(kind => [...new Set(preview[kind])].map(id => (
                <label key={kind + id} className="ao-recovery__typed ao-wrap">{t(`portable.${kind}`)} {id}
                  <input className="dk-input" list={listId + kind} autoComplete="off" spellCheck={false} value={Object.hasOwn(mapping[kind], id) ? mapping[kind][id] : ''}
                    onChange={e => changeMapping(kind, id, e.target.value)} />
                </label>
              )))}
              {!!preview.agents?.length && <Button size="sm" to="/app/agents" target="_blank" rel="noopener">{t('portable.agentImport')}</Button>}
            </>
          )}
          <Button size="sm" variant="primary" busy={busy === 'preview' || busy === 'export'}
            disabled={Array.from(passphrase).length < 12 || (importing ? !file?.size || tooLarge : !ids.length)}
            onClick={importing ? inspect : exportFile}>{t(importing ? 'portable.preview' : 'portable.download')}</Button>
          {preview && (
            <>
              {!!preview.paused?.length && <div className="ao-wrap">{t('portable.paused')} {preview.paused.join(', ')}</div>}
              {preview.blockers?.map((message, i) => <div key={i} className="ao-entry__note ao-wrap" data-tone="error">{message}</div>)}
              {!!preview.conflicts?.length && (
                <div className="ao-recovery__scope ao-wrap">
                  <strong>{preview.conflicts.join(', ')}</strong>
                  <label><input type="checkbox" className="dk-check" checked={replace} onChange={e => setReplace(e.target.checked)} />{t('portable.replace')}</label>
                </div>
              )}
              <Button size="sm" variant={replace ? 'danger' : 'primary'} busy={busy === 'restore'} disabled={!canRestore} onClick={restore}>{t('portable.restore')}</Button>
            </>
          )}
          {error && <div role="alert" className="ao-entry__note" data-tone="error">{error}</div>}
        </fieldset>
      )}
    </div>
  )
}
