/* eslint-disable no-unused-vars -- JSX component references */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import ConfirmDialog from '../ConfirmDialog'
import { addonsApi } from '../../utils/addonsClient'
import './host-access.css'
import { digestHex, fingerprintMatches, publisherError, publisherHeaders, publishersPath, rootBase64 } from './publisherReview'

function Details({ profile, t }) {
  return <dl className="ha-pub__fields">
    {['label', 'fingerprint', 'issuer', 'identity', 'repositories'].map(key => <div key={key} className="ha-pub__field" data-field={key}>
      <dt>{t(`publisher.${key}`)}</dt><dd>{key === 'repositories'
        ? <ul className="ha-pub__repos">{profile.repositories.map(repo => <li key={repo}>{repo}</li>)}</ul> : profile[key]}</dd>
    </div>)}
  </dl>
}

function Enrollment({ t, onSaved, onCancel }) {
  const [draft, setDraft] = useState({ label: '', issuer: '', identity: '', repositories: '', file: null })
  const [review, setReview] = useState(null)
  const [expected, setExpected] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const edit = (key, value) => {
    setDraft({ ...draft, [key]: value })
    setReview(null)
    setExpected('')
    setError('')
  }
  async function preview() {
    setBusy(true)
    setError('')
    try {
      const { file, label, issuer, identity, repositories } = draft
      const body = { label, issuer, identity, repositories: repositories.trim().split(/\r?\n/).map(s => s.trim()), trustedRoot: await rootBase64(file) }
      const profile = await addonsApi.call(`${publishersPath}/preview`, { method: 'POST', headers: publisherHeaders(), body })
      if (!profile?.reviewToken || !fingerprintMatches(profile.fingerprint, profile.fingerprint) || !Array.isArray(profile.repositories) || !profile.repositories.length) throw new Error()
      setReview({ body, profile: { label, issuer, identity, ...profile } })
    } catch (e) { setError(publisherError(e, 'publisher.previewFailed')) }
    finally { setBusy(false) }
  }
  const matches = review && fingerprintMatches(expected, review.profile.fingerprint)
  async function save() {
    if (!matches) return
    setBusy(true)
    setError('')
    try {
      await addonsApi.call(publishersPath, { method: 'POST', headers: publisherHeaders(), body: { ...review.body, expectedFingerprint: digestHex(expected), reviewToken: review.profile.reviewToken } })
      onSaved()
    } catch (e) {
      setError(publisherError(e, 'publisher.saveFailed'))
      setReview(null)
      setExpected('')
    } finally { setBusy(false) }
  }
  const textField = key => <label className="ao-field"><span>{t(`publisher.${key}`)}</span><input required className="dk-input" value={draft[key]} onChange={e => edit(key, e.target.value)} /></label>
  return <form onSubmit={e => { e.preventDefault(); if (!busy) { if (review) save(); else preview() } }}>
    <fieldset disabled={busy} className="ha-pub__form">
      <legend className="ha-form__title">{t('publisher.open')}</legend>
      {textField('label')}
      <label className="ao-field"><span>{t('publisher.root')}</span><input type="file" required className="ha-pub__file" accept=".json,application/json" onChange={e => edit('file', e.target.files[0])} /></label>
      {textField('issuer')}{textField('identity')}
      <label className="ao-field ha-pub__wide"><span>{t('publisher.repositories')}</span><textarea required className="dk-input" rows={4} spellCheck={false} placeholder="registry.example/team/addon" value={draft.repositories} onChange={e => edit('repositories', e.target.value)} /></label>
      {review && <><Details profile={review.profile} t={t} />
        <p className="ha-form__hint ha-pub__wide">{t('publisher.independent')}</p>
        <label className="ao-field ha-pub__wide"><span>{t('publisher.expected')}</span><input required className="dk-input" autoComplete="off" spellCheck={false} value={expected} onChange={e => setExpected(e.target.value)} /></label>
        {expected && !matches && <Callout tone="warn">{t('publisher.mismatch')}</Callout>}
      </>}
      {error && <div role="alert"><Callout tone="error">{t(error)}</Callout></div>}
      <div className="ha-pub__acts ha-pub__wide"><Button onClick={onCancel}>{t('approval.cancel')}</Button> <Button type="submit" variant="primary" disabled={busy || (review && !matches)}>{t(review ? 'publisher.add' : 'publisher.review')}</Button></div>
    </fieldset>
  </form>
}

export default function TrustedPublishers() {
  const { t } = useTranslation('addons')
  const [list, setList] = useState(null)
  const [reload, setReload] = useState(0)
  const [editing, setEditing] = useState(false)
  const [target, setTarget] = useState(null)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState(false)
  useEffect(() => {
    const ctl = new AbortController()
    addonsApi.call(publishersPath, { signal: ctl.signal }).then(data => {
      if (!Array.isArray(data?.publishers)) throw new Error()
      if (!ctl.signal.aborted) setList(data)
    }).catch(e => { if (!ctl.signal.aborted) setError(publisherError(e, 'publisher.listFailed')) })
    return () => ctl.abort()
  }, [reload])
  function refresh() { setError(''); setList(null); setReload(v => v + 1) }
  async function remove() {
    setPending(true)
    try {
      await addonsApi.call(`${publishersPath}/${encodeURIComponent(target.id)}`, { method: 'DELETE', headers: publisherHeaders(target.id), body: { revision: list.revision } })
      refresh()
    } catch (e) {
      setList(null)
      setError(publisherError(e, 'publisher.removeFailed'))
    }
    finally { setTarget(null); setPending(false) }
  }
  return <section aria-label={t('publisher.title')} className="ha-section ha-pub" data-testid="trusted-publishers">
    <header className="ha-section__head"><h2 className="ha-section__title">{t('publisher.title')}</h2></header>
    {success && <p role="status" className="ha-pub__ok">{t('publisher.success')}</p>}
    {error && <div role="alert"><Callout tone="error">{t(error)} <Button onClick={refresh}>{t('catalog.retry')}</Button></Callout></div>}
    {list && <>{list.publishers.length > 0 && <div className="ha-pub__list">{list.publishers.map(profile => <article key={profile.id} className="ha-pub__entry"><Details profile={profile} t={t} />
      <div className="ha-pub__acts"><Button size="sm" variant="danger-ghost" disabled={editing || !Number.isSafeInteger(list.revision) || list.revision < 1} onClick={() => { setSuccess(false); setError(''); setTarget(profile) }}>{t('publisher.remove')}</Button></div></article>)}</div>}
      {editing ? <Enrollment t={t} onCancel={() => setEditing(false)} onSaved={() => { setEditing(false); setSuccess(true); refresh() }} />
        : <div className="ha-pub__acts"><Button icon="plus" onClick={() => { setSuccess(false); setError(''); setEditing(true) }}>{t('publisher.open')}</Button></div>}
    </>}
    <ConfirmDialog open={!!target} danger pending={pending} title={t('publisher.remove')} confirmLabel={t('publisher.remove')} onCancel={() => setTarget(null)} onConfirm={remove}
      message={target && <><p>{t('publisher.withdraw')}</p><Details profile={target} t={t} /></>} />
  </section>
}
