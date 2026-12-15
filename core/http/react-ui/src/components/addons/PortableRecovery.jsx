// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- this config does not count JSX references */
import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { fileToBase64 } from '../../utils/api.js'
import { Button, Callout, Tabs, TabPanel, Tag } from '../ui'
import LoadingSpinner from '../LoadingSpinner'
import { newOperationId } from '../catalog/catalogState.js'
import { recoveryErrorKey } from './recoveryState.js'
import {
  archiveScope, chunk, exportRows, maxAddons, maxArchive, passphraseValid, restoreReady, selectableIds,
} from './portableState.js'
import {
  AddonItem, AgentChoices, FileDrop, Handoff, MappingRow, PassphraseField, Step, UserChoices,
} from './PortableParts.jsx'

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

// The portable backup panel of one add-on (`addonId` given) or of many. In
// the first it moves that add-on alone: no list, and an archive of other
// add-ons is refused, because the owner restores every add-on an archive
// holds. In the second it lists the installed add-ons, with select all.
export function PortablePanel({ api, addonId = '', refresh }) {
  const { t } = useTranslation('addons')
  const single = Boolean(addonId)
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '')
  const listId = useId()
  const [view, setView] = useState('export')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [load, setLoad] = useState({ status: 'loading', rows: [] })
  const [pending, setPending] = useState([])
  const [ids, setIds] = useState([])
  const [file, setFile] = useState(null)
  const [passphrase, setPassphrase] = useState('')
  const [preview, setPreview] = useState(null)
  const [mapping, setMapping] = useState({ users: {}, agents: {} })
  const [replace, setReplace] = useState(false)
  const [resultNotice, setResultNotice] = useState(null)
  const importing = view === 'import'

  function clearPreview() {
    setPreview(null)
    setMapping({ users: {}, agents: {} })
    setReplace(false)
  }

  function reset(next) {
    setView(next)
    setFile(null)
    setPassphrase('')
    setResultNotice(null)
    setError('')
    clearPreview()
  }

  const send = useCallback((action, body) => api.recovery.portable(action, { ...body, operationId: newOperationId() }), [api])

  async function run(action, task) {
    setBusy(action)
    setError('')
    try {
      await task(body => send(action, body))
    } catch (e) {
      setError(t(`recovery.errors.${recoveryErrorKey(e)}`))
    } finally {
      setBusy('')
    }
  }

  // The inventory is read when the panel opens: the add-ons the person may
  // move, what each requires and leaves out, and the restores that wait for
  // a handoff.
  const loadInventory = useCallback(async () => {
    setLoad({ status: 'loading', rows: [] })
    try {
      const installed = await api.installed()
      const handoffs = new Map()
      const addons = []
      const wanted = addonId ? [addonId] : installed.map(a => a.id)
      for (const part of chunk(wanted, maxAddons)) {
        const result = await send('inventory', { ids: part })
        addons.push(...(result.addons || []))
        for (const item of result.handoffs || []) {
          if (item.paused?.length) handoffs.set(item.restore_id, item)
        }
      }
      const rows = exportRows(addonId ? addons.filter(a => a.id === addonId) : addons, installed)
      setLoad({ status: 'ready', rows })
      // The page of one add-on shows the handoffs that hold it paused.
      setPending([...handoffs.values()].filter(h => !addonId || h.paused.includes(addonId)))
      setIds(addonId && rows.some(r => !r.unsupported) ? [addonId] : [])
    } catch (e) {
      setLoad({ status: 'error', rows: [], error: t(`recovery.errors.${recoveryErrorKey(e)}`) })
    }
  }, [api, addonId, send, t])

  useEffect(() => { loadInventory() }, []) // eslint-disable-line react-hooks/exhaustive-deps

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
      setResultNotice({ kind: 'resumed' })
      refresh?.()
    })
  }

  function exportFile() {
    run('export', async send => {
      const { archive, omissions } = await send({ ids, passphrase })
      download(archive)
      setResultNotice({ kind: 'exported', omissions })
      setPassphrase('')
      refresh?.()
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
      reset('import')
      setResultNotice({ kind: 'restored', omissions: result.omissions })
      refresh?.()
    })
  }

  // Any edit of a mapping invalidates the owner's decision and the person's consent.
  function changeMapping(kind, id, value) {
    const next = { ...mapping[kind], [id]: value }
    if (!value) delete next[id]
    setMapping({ ...mapping, [kind]: next })
    setPreview({ ...preview, restore_id: '', blockers: [], conflicts: [], omissions: [], paused: [] })
    setReplace(false)
  }

  const rows = load.rows
  const selectable = useMemo(() => selectableIds(rows), [rows])
  const allSelected = selectable.length > 0 && selectable.every(id => ids.includes(id))
  const scope = archiveScope(preview, addonId)
  const canRestore = restoreReady(preview, { replace, addonId })
  const tooLarge = file?.size > maxArchive
  const passOk = passphraseValid(passphrase)
  const loading = load.status === 'loading'
  const mapIds = (kind) => [...new Set(preview?.[kind])]

  const resultText = {
    exported: t('portable.exported'),
    restored: t('portable.restored'),
    resumed: t('portable.resumed'),
  }

  return (
    <fieldset className="ao-portable" disabled={!!busy} aria-busy={!!busy || undefined} aria-label={t('portable.title')} data-mode={single ? 'one' : 'many'}>
      <p className="ao-portable__lead">
        {single ? t('portable.oneDesc', { name: rows[0]?.record?.title || addonId }) : t('portable.manyDesc')}
      </p>

      {resultNotice && (
        <Callout tone="ok" role="status" title={resultText[resultNotice.kind]} testId="portable-result">
          {resultNotice.kind === 'exported' && t('portable.keepApart')}
          {!!resultNotice.omissions?.length && <span className="ao-pt-result__omit"> {t('portable.omitted')} {resultNotice.omissions.join(', ')}</span>}
        </Callout>
      )}

      {pending.map(item => <Handoff key={item.restore_id} pending={item} resume={resume} busy={busy === 'handoff'} />)}

      <Tabs variant="pill" label={t('portable.title')} idPrefix={uid} value={view} onChange={reset}
        items={[
          { id: 'export', label: t('portable.export'), icon: 'export' },
          { id: 'import', label: t('portable.import'), icon: 'import' },
        ]} />

      <TabPanel idPrefix={uid} value={view} flush className="ao-pt-panel">
        {load.status === 'error' && !importing && (
          <Callout tone="error" role="alert" actions={<Button size="sm" icon="refresh" onClick={loadInventory}>{t('portable.retry')}</Button>}>
            {t('portable.loadFailed')} {load.error}
          </Callout>
        )}

        {!importing && (
          <>
            <Step n={1} title={single ? t('portable.stepAddon') : t('portable.stepAddons')} hint={t('portable.scope')}>
              {loading && <div className="ao-pt-loading"><LoadingSpinner size="sm" label={t('portable.loading')} /> {t('portable.loading')}</div>}
              {!loading && load.status === 'ready' && rows.length === 0 && <p className="ao-quiet">{t('portable.none')}</p>}
              {!loading && rows.length > 0 && (
                <>
                  {!single && (
                    <div className="ao-pt-listbar">
                      <label className="ao-pt-check">
                        <input type="checkbox" className="dk-check" checked={allSelected} disabled={!selectable.length}
                          onChange={e => setIds(e.target.checked ? selectable : [])} />
                        {t('portable.selectAll')}
                      </label>
                      <span className="ao-pt-listbar__count" aria-live="polite">{t('portable.selected', { count: ids.length, total: selectable.length })}</span>
                    </div>
                  )}
                  <div className="ao-pt-list" role="group" aria-label={t('portable.stepAddons')}>
                    {rows.map(item => {
                      const picked = ids.includes(item.id)
                      const missing = single ? [] : (item.dependencies || []).filter(d => picked && !ids.includes(d))
                      return (
                        <AddonItem key={item.id} item={item} record={item.record} missing={missing}
                          hint={single && item.dependencies?.length ? t('portable.depsHintOne') : ''}
                          checked={single ? undefined : picked}
                          disabled={!!item.unsupported || (ids.length >= maxAddons && !picked)}
                          onChange={on => setIds(on ? [...ids, item.id] : ids.filter(id => id !== item.id))} />
                      )
                    })}
                  </div>
                  {!single && selectable.length > maxAddons && <p className="ao-pt-note">{t('portable.maxAddons', { max: maxAddons })}</p>}
                </>
              )}
            </Step>
            <Step n={2} title={t('portable.stepPassphrase')}>
              <PassphraseField value={passphrase} onChange={setPassphrase} hint={t('portable.passwordHint')} />
            </Step>
            <div className="ao-pt-actions">
              <Button variant="primary" icon="download" busy={busy === 'export'} disabled={!passOk || !ids.length} onClick={exportFile}>{t('portable.download')}</Button>
              {busy === 'export' && <span className="ao-pt-actions__say" role="status">{t('portable.exporting')}</span>}
            </div>
          </>
        )}

        {importing && (
          <>
            <Step n={1} title={t('portable.stepFile')}>
              <FileDrop file={file} onFile={f => { setFile(f); clearPreview() }} />
            </Step>
            <Step n={2} title={t('portable.stepUnlock')}>
              <PassphraseField value={passphrase} onChange={v => { setPassphrase(v); clearPreview() }} strength={false} hint={t('portable.passwordOpenHint')} />
            </Step>
            <div className="ao-pt-actions">
              <Button variant={preview ? 'secondary' : 'primary'} icon="search" busy={busy === 'preview'} disabled={!passOk || !file?.size || tooLarge} onClick={inspect}>{t('portable.preview')}</Button>
              {busy === 'preview' && <span className="ao-pt-actions__say" role="status">{t('portable.previewing')}</span>}
            </div>

            {preview && (
              <Step n={3} title={t('portable.stepReview')} testId="portable-review">
                <div className="ao-pt-list" role="group" aria-label={t('portable.contents')}>
                  {preview.addons?.map(item => <AddonItem key={item.id} item={item} />)}
                </div>

                {scope.kind === 'other' && (
                  <Callout tone="error" role="alert" title={t('portable.scopeTitle')}>{t('portable.scopeOther', { others: scope.others.join(', ') })}</Callout>
                )}
                {scope.kind === 'absent' && (
                  <Callout tone="error" role="alert" title={t('portable.scopeTitle')}>{t('portable.scopeAbsent', { others: scope.others.join(', ') })}</Callout>
                )}

                {!!preview.omissions?.length && (
                  <p className="ao-pt-note">{t('portable.omitted')} {preview.omissions.join(', ')}</p>
                )}

                {(!!preview.users?.length || !!preview.agents?.length) && (
                  <div className="ao-pt-maps">
                    <h4 className="ao-pt-maps__title">{t('portable.mapTitle')}</h4>
                    <p className="ao-pt-note">{t('portable.mapHint')}</p>
                    {!!preview.users?.length && <UserChoices list={listId + 'users'} />}
                    {!!preview.agents?.length && <AgentChoices list={listId + 'agents'} />}
                    {['users', 'agents'].flatMap(kind => mapIds(kind).map(id => (
                      <MappingRow key={kind + id} kind={kind} source={id} list={listId + kind}
                        value={Object.hasOwn(mapping[kind], id) ? mapping[kind][id] : ''} onChange={v => changeMapping(kind, id, v)} />
                    )))}
                    {!!preview.agents?.length && (
                      <div className="ao-pt-maps__agents">
                        <Button size="sm" icon="external-link" to="/app/agents" target="_blank" rel="noopener">{t('portable.agentImport')}</Button>
                        <span className="ao-pt-note">{t('portable.agentImportHint')}</span>
                      </div>
                    )}
                  </div>
                )}

                {!!preview.paused?.length && (
                  <Callout tone="info" icon="pause">{t('portable.pausedAfter')} {preview.paused.map(p => <Tag key={p} mono>{p}</Tag>)}</Callout>
                )}
                {preview.blockers?.map((message, i) => <Callout key={i} tone="error" testId="portable-blocker">{message}</Callout>)}

                {!!preview.conflicts?.length && (
                  <Callout tone="warn" title={t('portable.conflictTitle')} testId="portable-conflicts">
                    {t('portable.conflictBody')}
                    <span className="ao-pt-conflicts">{preview.conflicts.map(c => <Tag key={c} tone="warn" mono>{c}</Tag>)}</span>
                    <label className="ao-pt-check ao-pt-check--consent">
                      <input type="checkbox" className="dk-check" checked={replace} onChange={e => setReplace(e.target.checked)} />
                      {t('portable.replace')}
                    </label>
                  </Callout>
                )}

                <div className="ao-pt-actions">
                  <Button variant="primary" icon="import" busy={busy === 'restore'} disabled={!canRestore} onClick={restore}>{t('portable.restore')}</Button>
                  {busy === 'restore' && <span className="ao-pt-actions__say" role="status">{t('portable.restoring')}</span>}
                </div>
              </Step>
            )}
          </>
        )}
      </TabPanel>

      {error && <Callout tone="error" role="alert">{error}</Callout>}
    </fieldset>
  )
}

// The disclosure of the Data recovery panel of one add-on: a button that
// opens the portable backup of that add-on alone.
export default function PortableRecovery({ api, addonId, refresh }) {
  const { t } = useTranslation('addons')
  const [open, setOpen] = useState(false)
  const panel = useId()
  return (
    <div className="ao-recovery">
      <div className="ao-recovery__bar">
        <Button size="sm" icon="lock" aria-expanded={open} aria-controls={panel} onClick={() => setOpen(!open)}>{t('portable.title')}</Button>
      </div>
      {open && <div id={panel}><PortablePanel api={api} addonId={addonId} refresh={refresh} /></div>}
    </div>
  )
}
