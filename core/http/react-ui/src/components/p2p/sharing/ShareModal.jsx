/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../../Dialog'
import { Button, Callout, Segmented, SkeletonRows } from '../../ui'
import { p2pSharesApi } from '../../../utils/api'
import { shortPeer } from '../../../utils/p2p'
import { AUDIENCES, KIND_ACCESS, SHARE_KINDS, audienceList, createBody, emptyForm, formOf, formProblem, patchBody } from '../../../utils/sharing'
import './sharing.css'

// The one Share modal of the sharing center: what (kind and resource), who
// (audience) and what they may do (access, tools, caps). With `share` it edits
// the name, the audience and the tools of a share that exists; its kind and
// resource stay.
export default function ShareModal({ share = null, initialKind = 'folder', onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const editing = Boolean(share)
  const [form, setForm] = useState(() => (share ? formOf(share) : emptyForm(initialKind)))
  const [res, setRes] = useState({ status: 'loading' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const uid = useId()
  const set = (patch) => setForm(f => ({ ...f, ...patch }))

  useEffect(() => {
    let live = true
    setRes({ status: 'loading' })
    p2pSharesApi.resources(form.kind)
      .then(data => { if (live) setRes({ status: 'ready', data }) })
      .catch(err => { if (live) setRes({ status: 'error', error: err }) })
    return () => { live = false }
  }, [form.kind])

  const options = res.status === 'ready' ? (res.data.options || []) : []
  const chosen = options.find(o => o.ref === form.ref)
  const problem = formProblem(form)
  const key = audienceList(form.audience.mode)
  const choices = res.status === 'ready' && key
    ? (res.data[key] || []).map(c => ({ id: c.peer_id || c.id, label: c.name || (c.peer_id ? shortPeer(c.peer_id) : c.id) }))
    : []

  const pickKind = (kind) => setForm({ ...emptyForm(kind), audience: form.audience })
  const toggle = (list, id) => {
    const cur = form.audience[list] || []
    set({ audience: { ...form.audience, [list]: cur.includes(id) ? cur.filter(x => x !== id) : [...cur, id] } })
  }
  const toggleTool = (id) => set({ tools: form.tools.includes(id) ? form.tools.filter(x => x !== id) : [...form.tools, id] })

  const save = async () => {
    setBusy(true); setError('')
    try {
      const out = editing
        ? await p2pSharesApi.update(share.id, patchBody(form, share))
        : await p2pSharesApi.create(createBody(form))
      onDone(out, editing)
    } catch (err) {
      setError(t('sharing.modal.failed', { message: err?.message || '' }))
      setBusy(false)
    }
  }

  return (
    <Dialog
      wide title={editing ? t('sharing.modal.titleEdit', { name: share.name }) : t('sharing.modal.titleNew')}
      onClose={onClose} pending={busy} closeLabel={t('sharing.modal.close')} labelId={`${uid}-title`} testId="sharing-modal"
      foot={(
        <>
          <Button onClick={onClose} disabled={busy}>{t('sharing.modal.cancel')}</Button>
          <Button variant="primary" busy={busy} disabled={Boolean(problem)} onClick={save} data-testid="sharing-modal-save">
            {t(editing ? 'sharing.modal.save' : 'sharing.modal.create')}
          </Button>
        </>
      )}
    >
      <div className="sharing-form">
        {!editing && (
          <fieldset className="sharing-field">
            <legend className="dk-label">{t('sharing.modal.kind')}</legend>
            <Segmented
              mode="radio" label={t('sharing.modal.kind')} value={form.kind} onChange={pickKind} itemTestId="sharing-kind-"
              options={SHARE_KINDS.map(k => ({ id: k, label: t(`sharing.kind.${k}.title`) }))}
            />
            <p className="dk-hint" data-testid="sharing-kind-body">{t(`sharing.kind.${form.kind}.body`)}</p>
          </fieldset>
        )}

        {!editing && form.kind === 'folder' && (
          <div className="sharing-field">
            <label className="dk-label" htmlFor={`${uid}-path`}>{t('sharing.modal.folderPath')}</label>
            <input
              id={`${uid}-path`} className="dk-input dk-mono" autoComplete="off" spellCheck={false} data-autofocus
              value={form.ref} placeholder={t('sharing.modal.folderPlaceholder')} onChange={e => set({ ref: e.target.value })}
              aria-describedby={`${uid}-path-hint`} data-testid="sharing-modal-path"
            />
            <p className="dk-hint" id={`${uid}-path-hint`}>{t('sharing.modal.folderHint')}</p>
          </div>
        )}

        {!editing && form.kind !== 'folder' && (
          <div className="sharing-field">
            <label className="dk-label" htmlFor={`${uid}-ref`}>{t('sharing.modal.resource')}</label>
            {res.status === 'loading' && <SkeletonRows count={1} />}
            {res.status === 'error' && <Callout tone="error" role="alert">{t('sharing.loadFailed')}</Callout>}
            {res.status === 'ready' && options.length === 0 && <p className="dk-hint">{t('sharing.modal.noOptions')}</p>}
            {res.status === 'ready' && options.length > 0 && (
              <div className="dk-select-wrap">
                <select id={`${uid}-ref`} className="dk-select" value={form.ref} onChange={e => set({ ref: e.target.value })} data-testid="sharing-modal-resource">
                  <option value="">{t('sharing.modal.pick')}</option>
                  {options.map(o => (
                    <option key={o.ref} value={o.ref}>{o.name}{o.shared ? ` (${t('sharing.modal.alreadyShared')})` : ''}</option>
                  ))}
                </select>
              </div>
            )}
          </div>
        )}

        <div className="sharing-field">
          <label className="dk-label" htmlFor={`${uid}-name`}>{t('sharing.modal.name')}</label>
          <input
            id={`${uid}-name`} className="dk-input" autoComplete="off" maxLength={64}
            value={form.name} placeholder={chosen?.name || t('sharing.modal.namePlaceholder')} onChange={e => set({ name: e.target.value })}
            data-testid="sharing-modal-name"
          />
        </div>

        <fieldset className="sharing-field">
          <legend className="dk-label">{t('sharing.modal.audience')}</legend>
          <Segmented
            mode="radio" label={t('sharing.modal.audience')} value={form.audience.mode} itemTestId="sharing-audience-"
            onChange={mode => set({ audience: { ...form.audience, mode } })}
            options={AUDIENCES.map(a => ({ id: a, label: t(`sharing.audience.${a}`) }))}
          />
          <p className="dk-hint">{t('sharing.modal.audienceHint')}</p>
          {key && res.status === 'ready' && choices.length === 0 && <p className="dk-hint" data-testid="sharing-audience-none">{t('sharing.audience.none')}</p>}
          {key && choices.length > 0 && (
            <ul className="sharing-checks" aria-label={t(`sharing.audience.${form.audience.mode}`)} data-testid="sharing-audience-list">
              {choices.map(c => (
                <li key={c.id}>
                  <label className="sharing-check">
                    <input className="dk-check" type="checkbox" checked={(form.audience[key] || []).includes(c.id)} onChange={() => toggle(key, c.id)} />
                    <span>{c.label}</span>
                  </label>
                </li>
              ))}
            </ul>
          )}
          {form.audience.mode === 'groups' && (
            <a className="sharing-link" href="/app/p2p/groups">{t('sharing.audience.editGroups')}</a>
          )}
        </fieldset>

        <div className="sharing-field">
          <span className="dk-label">{t('sharing.modal.access')}</span>
          <p className="sharing-access" data-testid="sharing-modal-access">{t(`sharing.access.${KIND_ACCESS[form.kind]}`)}</p>
        </div>

        {form.kind === 'agent' && (chosen || editing) && (
          <fieldset className="sharing-field">
            <legend className="dk-label">{t('sharing.modal.tools')}</legend>
            <p className="dk-hint">{t('sharing.modal.toolsHint')}</p>
            {((chosen?.tools) || options.find(o => o.ref === form.ref)?.tools || []).length === 0 && <p className="dk-hint">{t('sharing.modal.noAgentTools')}</p>}
            <ul className="sharing-checks" data-testid="sharing-tools">
              {(chosen?.tools || options.find(o => o.ref === form.ref)?.tools || []).map(tool => (
                <li key={tool.id}>
                  <label className="sharing-check">
                    <input className="dk-check" type="checkbox" checked={form.tools.includes(tool.id)} onChange={() => toggleTool(tool.id)} data-testid={`sharing-tool-${tool.id}`} />
                    <span>{tool.name} <span className="sharing-sub">{tool.description}</span></span>
                  </label>
                </li>
              ))}
            </ul>
          </fieldset>
        )}

        {form.kind === 'worker' && !editing && (
          <fieldset className="sharing-field">
            <legend className="dk-label">{t('sharing.modal.caps')}</legend>
            <div className="sharing-caps">
              <label className="sharing-cap">
                <span className="dk-label">{t('sharing.modal.maxVram')}</span>
                <input className="dk-input" type="number" min="0" inputMode="numeric" value={form.caps.max_vram_gb}
                  onChange={e => set({ caps: { ...form.caps, max_vram_gb: e.target.value } })} data-testid="sharing-cap-vram" />
              </label>
              <label className="sharing-cap">
                <span className="dk-label">{t('sharing.modal.maxParallel')}</span>
                <input className="dk-input" type="number" min="0" inputMode="numeric" value={form.caps.max_parallel}
                  onChange={e => set({ caps: { ...form.caps, max_parallel: e.target.value } })} data-testid="sharing-cap-parallel" />
              </label>
            </div>
            <p className="dk-hint">{t('sharing.modal.capsHint')}</p>
            <label className="sharing-check">
              <input className="dk-check" type="checkbox" checked={form.autoApprove} onChange={e => set({ autoApprove: e.target.checked })} />
              <span>{t('sharing.modal.autoApprove')}</span>
            </label>
          </fieldset>
        )}

        {problem && <p className="dk-hint" data-testid="sharing-modal-problem">{t(`sharing.modal.problem.${problem}`)}</p>}
        {error && <Callout tone="error" role="alert" testId="sharing-modal-error">{error}</Callout>}
      </div>
    </Dialog>
  )
}
