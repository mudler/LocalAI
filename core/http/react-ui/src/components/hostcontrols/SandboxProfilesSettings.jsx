/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, Switch } from '../ui'
import { createHostSettingsClient } from '../../utils/hostSettingsClient'
import { createAddonsApi } from '../../utils/addonsApi'
import { chatSandboxProfileApi } from '../../utils/api'
import { apiUrl } from '../../utils/basePath'
import { useHostSettings } from '../../hooks/useHostSettings'
import {
  POLL_MS, customError, emptyCustom, everyone, needsPolling, normalizePolicy, parseQuota, parseTools, parseUsers, policyToSend, removeCustom,
  samePolicy, setPinned, toggleRole, withAccess,
} from '../../utils/chatSandboxProfile'
import CustomProfilesEditor from './CustomProfilesEditor'
import './sandboxprofiles.css'

// A row of the editor. A saved profile keeps its ID, which names its access.
// A new one is known by a key that no profile ID can equal until it is saved, so
// typing an ID that passes through another one never touches its restriction.
const savedRow = (c) => ({ ...c, tools: [...c.tools], toolsText: c.tools.join(', '), key: c.id, saved: true })
const toProfile = (row) => ({
  id: row.id.trim(), title: row.title.trim(), description: row.description.trim(), image: row.image.trim(),
  cpus: row.cpus, memory_mib: row.memory_mib, disk_mib: row.disk_mib,
  // Untouched tools stay as saved: a name set through the API may hold a comma.
  tools: row.toolsText === row.tools.join(', ') ? row.tools : parseTools(row.toolsText),
})
const NONE = []

// The sandbox-profiles control on the Sandbox add-on's Settings tab: the
// default profile, who may use each profile, the memory and disk cap of a
// sandbox, the pin of a profile to its previous image and the profiles the
// administrator adds. It edits the owner policy keys sandbox_profiles and
// sandbox_custom_profiles. Nothing is restricted until an administrator
// restricts it: an empty choice of roles and users means everyone.
export default function SandboxProfilesSettings() {
  const { t } = useTranslation('chats')
  const client = useMemo(() => createHostSettingsClient({ api: createAddonsApi({ base: apiUrl }) }), [])
  const owner = useHostSettings(client, 'sandbox-profiles')
  const saved = owner.snapshot?.policy.sandbox_profiles
  // The list comes from the setting: the admin view leaves custom profiles out
  // on a backend that runs no images.
  const savedCustom = owner.snapshot?.policy.sandbox_custom_profiles || NONE
  const [rows, setRows] = useState([])
  const newRows = useRef(0)
  // Reads left after "Prepare now": the pull may not show in the first one.
  const [watch, setWatch] = useState(0)
  const [reads, setReads] = useState(0)
  const [view, setView] = useState(null)
  const [builtinDefault, setBuiltinDefault] = useState('')
  const [loadError, setLoadError] = useState(false)
  const [draft, setDraft] = useState(null)
  const [memory, setMemory] = useState('')
  const [disk, setDisk] = useState('')
  const [users, setUsers] = useState({})

  useEffect(() => {
    let live = true
    chatSandboxProfileApi.admin().then(r => { if (live) setView(r) }).catch(() => { if (live) setLoadError(true) })
    // The default a chat gets while the policy names none: the server decides.
    chatSandboxProfileApi.list().then(r => { if (live) setBuiltinDefault(r?.default || '') }).catch(() => {})
    return () => { live = false }
  }, [saved])
  const polling = needsPolling(view) || watch > 0
  useEffect(() => {
    if (!polling) return undefined
    let live = true
    const timer = setTimeout(async () => {
      // A failed read keeps the last view and is tried again.
      const next = await chatSandboxProfileApi.admin().catch(() => null)
      if (!live) return
      if (next) setView(next)
      setWatch(n => Math.max(0, n - 1))
      setReads(n => n + 1)
    }, POLL_MS)
    return () => { live = false; clearTimeout(timer) }
  }, [polling, reads])
  useEffect(() => {
    if (!saved) return
    const p = normalizePolicy(saved)
    setDraft(p)
    setMemory(p.memory_mib ? String(p.memory_mib) : '')
    setDisk(p.disk_mib ? String(p.disk_mib) : '')
    setUsers(Object.fromEntries(Object.entries(p.access).map(([id, a]) => [id, (a.users || []).join(', ')])))
    setRows(savedCustom.map(savedRow))
  }, [saved, savedCustom])

  if (loadError) return <Callout tone="error" testId="sandbox-profiles-load-error">{t('sandboxProfile.admin.loadError')}</Callout>
  if (!view || !draft) return null
  // An older server sends neither custom_supported nor custom.
  const customSupported = view.custom_supported === true
  const shipped = (view.profiles || []).filter(p => !p.custom)
  const offered = (id) => (view.profiles || []).find(p => p.custom && p.id === id)
  const custom = rows.map(toProfile)
  const customChanged = JSON.stringify(custom) !== JSON.stringify(savedCustom.map(c => toProfile(savedRow(c))))
  const errors = customChanged ? custom.map((_, i) => customError(custom, i, shipped.map(p => p.id))) : []
  const states = Object.fromEntries(rows.flatMap((row, i) => {
    if (!row.saved) return []
    const before = savedCustom.find(c => c.id === row.id)
    return [[row.key, { view: offered(row.id), edited: !before || JSON.stringify(custom[i]) !== JSON.stringify(toProfile(savedRow(before))) }]]
  }))
  const listed = [
    ...shipped,
    ...(customSupported ? rows.map((row, i) => ({
      ...custom[i], id: row.key, title: custom[i].title || custom[i].id || t('sandboxProfile.admin.custom.new'), custom: true,
    })).filter(p => !shipped.some(s => s.id === p.id)) : []),
  ]
  const defaults = [...shipped, ...savedCustom.filter(c => rows.some(r => r.key === c.id))]
  const roles = view.roles || ['admin', 'user']
  const mem = parseQuota(memory), dsk = parseQuota(disk)
  const bad = Number.isNaN(mem) || Number.isNaN(dsk)
  // The restriction of a new profile moves to the ID it ends up with.
  const access = { ...draft.access }
  rows.forEach((row, i) => {
    if (row.saved || !access[row.key]) return
    access[custom[i].id] = access[row.key]
    delete access[row.key]
  })
  const next = { ...draft, access, memory_mib: Number.isNaN(mem) ? 0 : mem, disk_mib: Number.isNaN(dsk) ? 0 : dsk }
  const dirty = customChanged || !samePolicy(next, saved)
  const invalid = bad || errors.some(Boolean)
  const locked = owner.busy || !!owner.error
  const setUserText = (id, text) => {
    setUsers(u => ({ ...u, [id]: text }))
    setDraft(d => withAccess(d, id, { users: parseUsers(text) }))
  }
  const changeRow = (key, change) => setRows(list => list.map(r => (r.key === key ? { ...r, ...change } : r)))
  const addRow = () => {
    newRows.current += 1
    setRows(list => [...list, { ...emptyCustom(), toolsText: '', key: `~${newRows.current}`, saved: false }])
  }
  const removeRow = (row) => {
    // Only a saved row has an ID of its own to clean up after.
    setDraft(d => removeCustom(d, rows, row.key).policy)
    setUsers(({ [row.key]: _gone, ...rest }) => rest)
    setRows(list => list.filter(r => r.key !== row.key))
  }
  const save = () => owner.save({
    ...(customChanged ? { sandbox_custom_profiles: custom } : {}),
    sandbox_profiles: policyToSend(next),
  })
  return (
    <section className="sbp" aria-label={t('sandboxProfile.admin.title')} data-testid="sandbox-profiles-settings">
      <h3 className="sbp__title">{t('sandboxProfile.admin.title')}</h3>
      <p className="st-note">{t('sandboxProfile.admin.intro')}</p>
      <label className="sbp__field">
        <span>{t('sandboxProfile.admin.default')}</span>
        <select className="input" value={draft.default || builtinDefault} disabled={locked} onChange={e => setDraft({ ...draft, default: e.target.value })} data-testid="sandbox-profiles-default">
          {!draft.default && !builtinDefault && <option value="" />}
          {defaults.map(p => <option key={p.id} value={p.id}>{p.title}</option>)}
        </select>
      </label>
      <ul className="sbp__list" aria-label={t('sandboxProfile.admin.profiles')}>
        {listed.map((p, i) => {
          const every = everyone(draft, p.id)
          const pinId = `sbp-pin-${p.id}`
          return (
            <li key={p.id} className="sbp__row" data-testid={`sandbox-profile-row-${p.id}`}>
              <div className="sbp__head">
                <strong>{p.title}</strong>
                <span className="sbp__meta">{t('sandboxProfile.admin.limits', { cpus: p.cpus, memory: p.memory_mib, disk: p.disk_mib })}</span>
              </div>
              {p.description && <p className="sbp__meta">{p.description}</p>}
              <p className="sbp__meta">{t('sandboxProfile.tools', { tools: (p.tools || []).join(', ') })}</p>
              {i === 0 ? <p className="sbp__meta" data-testid="sandbox-profile-base-note">{t('sandboxProfile.admin.baseAlways')}</p> : (
                <fieldset className="sbp__who" disabled={locked}>
                  <legend>{t('sandboxProfile.admin.who')}</legend>
                  <span className="sbp__meta" data-testid={`sandbox-profile-who-${p.id}`}>{every ? t('sandboxProfile.admin.everyone') : t('sandboxProfile.admin.restricted')}</span>
                  {roles.map(r => (
                    <label key={r} className="sbp__check">
                      <input type="checkbox" className="dk-check" checked={(draft.access[p.id]?.roles || []).includes(r)} onChange={() => setDraft(toggleRole(draft, p.id, r))} data-testid={`sandbox-profile-role-${p.id}-${r}`} />
                      {t(`sandboxProfile.admin.role.${r}`, { defaultValue: r })}
                    </label>
                  ))}
                  <label className="sbp__field">
                    <span>{t('sandboxProfile.admin.users')}</span>
                    <input className="input" value={users[p.id] || ''} onChange={e => setUserText(p.id, e.target.value)} placeholder={t('sandboxProfile.admin.usersPlaceholder')} data-testid={`sandbox-profile-users-${p.id}`} />
                  </label>
                </fieldset>
              )}
              {!p.custom && <div className="sbp__pin">
                <span id={pinId}>{t('sandboxProfile.admin.pin')}</span>
                <Switch labelledBy={pinId} checked={draft.pin_previous.includes(p.id)} disabled={locked || !p.has_previous}
                  onChange={on => setDraft(setPinned(draft, p.id, on))} testId={`sandbox-profile-pin-${p.id}`} />
                {!p.has_previous && <span className="sbp__meta">{t('sandboxProfile.admin.noPrevious')}</span>}
              </div>}
            </li>
          )
        })}
      </ul>
      <div className="sbp__quota">
        <label className="sbp__field">
          <span>{t('sandboxProfile.admin.memory')}</span>
          <input className="input" type="number" min="0" step="1" inputMode="numeric" value={memory} placeholder={t('sandboxProfile.admin.noLimit')} disabled={locked} onChange={e => setMemory(e.target.value)} data-testid="sandbox-profiles-memory" />
        </label>
        <label className="sbp__field">
          <span>{t('sandboxProfile.admin.disk')}</span>
          <input className="input" type="number" min="0" step="1" inputMode="numeric" value={disk} placeholder={t('sandboxProfile.admin.noLimit')} disabled={locked} onChange={e => setDisk(e.target.value)} data-testid="sandbox-profiles-disk" />
        </label>
      </div>
      <p className="st-note">{t('sandboxProfile.admin.quotaHelp')}</p>
      {bad && <p className="st-note" role="alert" data-testid="sandbox-profiles-bad">{t('sandboxProfile.admin.badQuota')}</p>}
      {customSupported
        ? <CustomProfilesEditor rows={rows} errors={errors} states={states} locked={locked} onChange={changeRow} onAdd={addRow} onRemove={removeRow} onPrepared={() => setWatch(5)} />
        : <p className="st-note" data-testid="sandbox-custom-unsupported">{t('sandboxProfile.admin.custom.unsupported')}</p>}
      {owner.error && (
        <Callout tone="error" role="alert" testId="sandbox-profiles-owner-error"
          actions={<Button size="sm" variant="secondary" disabled={owner.busy} onClick={owner.reload}>{t('sandboxProfile.admin.reload')}</Button>}>
          {t('sandboxProfile.admin.ownerError', { message: owner.error.message })}
        </Callout>
      )}
      <Button variant="primary" disabled={!owner.snapshot || locked || invalid || !dirty} onClick={save} data-testid="sandbox-profiles-save">
        {t('sandboxProfile.admin.save')}
      </Button>
    </section>
  )
}
