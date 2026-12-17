/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useState } from 'react'
import { useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Dialog from '../components/Dialog'
import SideSheet from '../components/SideSheet'
import { HubHeader } from '../components/hub/HubHeader'
import P2PTabs from '../components/p2p/P2PTabs'
import { Button, Callout, EmptyState, LoadError, SkeletonRows, Tag, useLoad } from '../components/ui'
import { adminUsersApi, p2pGroupsApi, p2pNetApi } from '../utils/api'
import { isAssigned, memberCandidates, rowsByKind, sharedCount, withAssignment } from '../utils/p2pGroups'
import '../components/p2p/p2p.css'

// Swarm, P2P, Groups: the sharing groups, named sets of paired peers and
// local accounts ("family"), and the table of what is shared with whom: one
// row per resource, one column per group. A sharing group is not a federation
// group: that one routes a model name, this one says who sees a resource.
export default function P2PGroups() {
  const { t } = useTranslation('p2p')
  const { addToast } = useOutletContext() || {}
  const data = useLoad(async () => {
    const [groups, matrix] = await Promise.all([p2pGroupsApi.list(), p2pGroupsApi.matrix()])
    return { groups: groups?.groups || [], matrix }
  }, [])
  const [editing, setEditing] = useState(null) // null, 'new' or a group
  const [deleting, setDeleting] = useState(null)
  const reload = data.reload
  const ready = data.status === 'ready' ? data.data : null

  return (
    <div className="page page--medium p2p-page" data-testid="p2p-groups-page">
      <h1 className="dk-sr-only">{t('groups.title')}</h1>
      <HubHeader
        supporting={t('supporting')}
        actions={ready && ready.groups.length > 0 && (
          <Button variant="primary" icon="plus" onClick={() => setEditing('new')} data-testid="p2p-group-new">{t('groups.new')}</Button>
        )}
      />
      <P2PTabs />
      {data.status === 'loading' && <SkeletonRows count={3} />}
      {data.status === 'error' && <LoadError title={t('groups.loadFailed')} error={data.error} onRetry={data.retry} />}
      {ready && (
        <>
          <Callout tone="info">{t('groups.note')}</Callout>
          {ready.groups.length === 0
            ? (
              <EmptyState
                variant="first-run" icon="users" level={2} testId="p2p-groups-empty"
                title={t('groups.empty.title')} body={t('groups.empty.body')}
                actions={<Button variant="primary" icon="plus" onClick={() => setEditing('new')} data-testid="p2p-group-new">{t('groups.new')}</Button>}
              />
            )
            : (
              <>
                <GroupList groups={ready.groups} matrix={ready.matrix} onEdit={setEditing} onDelete={setDeleting} />
                <Matrix matrix={ready.matrix} addToast={addToast} reload={reload} />
              </>
            )}
        </>
      )}
      {editing && (
        <GroupSheet
          group={editing === 'new' ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={(g) => {
            addToast?.(t(editing === 'new' ? 'groups.created' : 'groups.saved', { name: g.name }), 'success')
            setEditing(null)
            reload()
          }}
        />
      )}
      {deleting && (
        <DeleteDialog
          group={deleting}
          onClose={() => setDeleting(null)}
          onDone={() => {
            addToast?.(t('groups.deleted', { name: deleting.name }), 'success')
            setDeleting(null)
            reload()
          }}
        />
      )}
    </div>
  )
}

function GroupList({ groups, matrix, onEdit, onDelete }) {
  const { t } = useTranslation('p2p')
  return (
    <section className="p2p-section" aria-labelledby="p2p-groups-title" data-testid="p2p-groups">
      <div className="p2p-section__head">
        <h2 className="p2p-h2" id="p2p-groups-title">{t('groups.list.title')} <span className="p2p-count dk-mono">{groups.length}</span></h2>
      </div>
      <div className="dk-table-wrap dk-table-wrap--flat">
        <table className="dk-table p2p-table">
          <caption className="dk-sr-only">{t('groups.list.caption')}</caption>
          <thead>
            <tr>
              <th scope="col">{t('groups.list.col.name')}</th>
              <th scope="col">{t('groups.list.col.members')}</th>
              <th scope="col" className="dk-hide-phone">{t('groups.list.col.people')}</th>
              <th scope="col" className="dk-hide-phone">{t('groups.list.col.shares')}</th>
              <th scope="col"><span className="dk-sr-only">{t('groups.list.col.actions')}</span></th>
            </tr>
          </thead>
          <tbody>
            {groups.map(g => (
              <tr key={g.id} data-testid={`p2p-group-${g.id}`}>
                <td><span className="p2p-cell-title">{g.name}</span></td>
                <td>
                  {g.members.length === 0 && <span className="p2p-cell-sub">{t('groups.list.noMembers')}</span>}
                  {g.members.map(m => (
                    <Tag key={m.peer_id} title={m.paired ? m.peer_id : t('groups.list.unpaired')}>
                      {m.label || m.peer_id.slice(0, 12)}{m.paired ? '' : ` (${t('groups.list.unpairedShort')})`}
                    </Tag>
                  ))}
                </td>
                <td className="dk-hide-phone">{g.people.map(p => p.name || p.id).join(', ') || <span className="p2p-cell-sub">{t('groups.list.noPeople')}</span>}</td>
                <td className="dk-hide-phone dk-mono">{sharedCount(matrix, g.id)}</td>
                <td className="p2p-cell-actions">
                  <Button size="sm" variant="ghost" onClick={() => onEdit(g)} data-testid={`p2p-group-edit-${g.id}`}>{t('groups.edit')}</Button>
                  <Button size="sm" variant="danger-ghost" onClick={() => onDelete(g)} data-testid={`p2p-group-delete-${g.id}`}>{t('groups.delete')}</Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}

// The resources by groups. A cell is a checkbox: on means the members of the
// group see the resource. Each change goes to the server at once.
function Matrix({ matrix, addToast, reload }) {
  const { t } = useTranslation('p2p')
  const [view, setView] = useState(matrix)
  const [busy, setBusy] = useState('')
  useEffect(() => { setView(matrix) }, [matrix])
  const sections = rowsByKind(view.rows)

  const toggle = async (row, group, on) => {
    const key = `${row.kind}:${row.id}:${group.id}`
    setBusy(key)
    setView(v => withAssignment(v, row.kind, row.id, group.id, on))
    try {
      await (on ? p2pGroupsApi.assign(group.id, row.kind, row.id) : p2pGroupsApi.unassign(group.id, row.kind, row.id))
    } catch (err) {
      addToast?.(t('groups.matrix.changeFailed', { message: err?.message || '' }), 'error')
    } finally {
      setBusy('')
      reload()
    }
  }

  return (
    <section className="p2p-section" aria-labelledby="p2p-matrix-title" data-testid="p2p-groups-matrix">
      <div className="p2p-section__head">
        <h2 className="p2p-h2" id="p2p-matrix-title">{t('groups.matrix.title')}</h2>
        <p className="p2p-section__note">{t('groups.matrix.note')}</p>
      </div>
      {sections.length === 0
        ? <Callout tone="info" testId="p2p-matrix-empty">{t('groups.matrix.empty')}</Callout>
        : (
          <div className="dk-table-wrap dk-table-wrap--flat">
            <table className="dk-table p2p-table">
              <caption className="dk-sr-only">{t('groups.matrix.caption')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('groups.matrix.resource')}</th>
                  {view.groups.map(g => <th scope="col" key={g.id}>{g.name}</th>)}
                </tr>
              </thead>
              {sections.map(sec => (
                <tbody key={sec.kind}>
                  <tr>
                    <th scope="rowgroup" colSpan={view.groups.length + 1} className="p2p-cell-sub">{t(`groups.kind.${sec.kind}`, { defaultValue: sec.kind })}</th>
                  </tr>
                  {sec.rows.map(r => (
                    <tr key={r.id} data-testid={`p2p-matrix-row-${r.kind}-${r.id}`}>
                      <th scope="row"><span className="p2p-cell-title">{r.name}</span></th>
                      {view.groups.map(g => (
                        <td key={g.id}>
                          <input
                            type="checkbox" className="dk-check"
                            checked={isAssigned(r, g.id)} disabled={busy !== ''}
                            aria-label={t('groups.matrix.cell', { resource: r.name, group: g.name })}
                            onChange={e => toggle(r, g, e.target.checked)}
                            data-testid={`p2p-matrix-cell-${r.kind}-${r.id}-${g.id}`}
                          />
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              ))}
            </table>
          </div>
        )}
    </section>
  )
}

// Makes or edits a group: its name, the paired devices and the local accounts.
function GroupSheet({ group, onClose, onSaved }) {
  const { t } = useTranslation('p2p')
  const id = useId()
  const [name, setName] = useState(group?.name || '')
  const [members, setMembers] = useState(() => (group?.members || []).map(m => m.peer_id))
  const [people, setPeople] = useState(() => (group?.people || []).map(p => p.id))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const devices = useLoad(async () => memberCandidates((await p2pNetApi.devices())?.devices), [])
  const users = useLoad(async () => {
    const d = await adminUsersApi.list()
    return Array.isArray(d) ? d : d?.users || []
  }, [])

  const flip = (list, set, v) => set(list.includes(v) ? list.filter(x => x !== v) : [...list, v])
  const save = async () => {
    setBusy(true); setError('')
    try {
      const body = { name: name.trim(), members, people }
      const g = group ? await p2pGroupsApi.update(group.id, body) : await p2pGroupsApi.create(body)
      onSaved(g)
    } catch (err) {
      setError(err?.message || '')
      setBusy(false)
    }
  }
  const deviceList = devices.status === 'ready' ? devices.data : []
  // A member that is no longer paired stays in the list so it can be removed.
  const stale = (group?.members || []).filter(m => !deviceList.some(d => d.peer_id === m.peer_id))
  const userList = users.status === 'ready' ? users.data : []

  return (
    <SideSheet
      title={t(group ? 'groups.sheet.editTitle' : 'groups.sheet.newTitle')} description={t('groups.sheet.description')}
      onClose={onClose} closeLabel={t('share.close')} labelId={`${id}-title`} testId="p2p-group-sheet"
      footer={(
        <>
          <Button onClick={onClose} disabled={busy}>{t('share.cancel')}</Button>
          <Button variant="primary" busy={busy} disabled={!name.trim()} onClick={save} data-testid="p2p-group-save">{t('groups.sheet.save')}</Button>
        </>
      )}
    >
      <div className="dk-field">
        <label className="dk-label" htmlFor={`${id}-name`}>{t('groups.sheet.name')}</label>
        <input
          id={`${id}-name`} className="dk-input" autoComplete="off" maxLength={64} value={name}
          onChange={e => setName(e.target.value)} placeholder={t('groups.sheet.namePlaceholder')} data-testid="p2p-group-name"
        />
      </div>
      <fieldset className="fed-pick">
        <legend className="dk-label">{t('groups.sheet.members', { count: members.length })}</legend>
        <p className="dk-hint">{t('groups.sheet.membersHint')}</p>
        {devices.status === 'ready' && deviceList.length === 0 && stale.length === 0 && <Callout tone="info">{t('groups.sheet.noDevices')}</Callout>}
        {[...deviceList.map(d => ({ peer_id: d.peer_id, label: d.label })), ...stale.map(m => ({ peer_id: m.peer_id, label: m.label, stale: true }))].map(d => (
          <label key={d.peer_id} className="fed-pick__option">
            <input type="checkbox" className="dk-check" checked={members.includes(d.peer_id)} onChange={() => flip(members, setMembers, d.peer_id)} data-testid={`p2p-group-member-${d.peer_id}`} />
            <span>{d.label || d.peer_id.slice(0, 12)}</span>
            {d.stale && <span className="p2p-cell-sub">{t('groups.list.unpairedShort')}</span>}
          </label>
        ))}
      </fieldset>
      {userList.length > 0 && (
        <fieldset className="fed-pick">
          <legend className="dk-label">{t('groups.sheet.people', { count: people.length })}</legend>
          <p className="dk-hint">{t('groups.sheet.peopleHint')}</p>
          {userList.map(u => (
            <label key={u.id} className="fed-pick__option">
              <input type="checkbox" className="dk-check" checked={people.includes(u.id)} onChange={() => flip(people, setPeople, u.id)} data-testid={`p2p-group-person-${u.id}`} />
              <span>{u.name || u.email || u.id}</span>
            </label>
          ))}
        </fieldset>
      )}
      {error && <Callout tone="error" role="alert" testId="p2p-group-error">{error}</Callout>}
    </SideSheet>
  )
}

function DeleteDialog({ group, onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const remove = async () => {
    setBusy(true); setError('')
    try {
      await p2pGroupsApi.remove(group.id)
      onDone()
    } catch (err) {
      setError(err?.message || '')
      setBusy(false)
    }
  }
  return (
    <Dialog
      role="alertdialog" title={t('groups.deleteTitle', { name: group.name })} onClose={onClose} pending={busy}
      closeLabel={t('share.close')} labelId="p2p-group-delete-title" testId="p2p-group-delete-dialog"
      foot={(
        <>
          <Button onClick={onClose} disabled={busy} data-autofocus>{t('share.cancel')}</Button>
          <Button variant="danger" busy={busy} onClick={remove} data-testid="p2p-group-delete-confirm">{t('groups.deleteConfirm')}</Button>
        </>
      )}
    >
      <p className="p2p-revoke__text">{t('groups.deleteBody')}</p>
      {error && <Callout tone="error" role="alert">{error}</Callout>}
    </Dialog>
  )
}
