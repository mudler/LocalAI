/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useState } from 'react'
import { useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import AdminPage from '../components/admin/AdminPage'
import ConfirmDialog from '../components/ConfirmDialog'
import PageLoading from '../components/PageLoading'
import { Button, Callout, StatusChip, Switch } from '../components/ui'
import { usePolling } from '../hooks/usePolling'
import { instanceJoinApi } from '../utils/api'
import { formatBytes } from '../utils/format'
import { isIdle, joinBody, joinView, normaliseOffer, offerChanged, offerFields, stateTone, MAX_LOADS, MAX_PERCENT } from '../utils/instanceJoin'
import '../components/swarm/addworker.css'

// "Join another instance": this instance lends the compute of its backends to
// another LocalAI instance, through a share link made on that instance. The
// link is a credential: it lives in this component's state only, never in the
// address, in storage or in a log, and the field is cleared after a join.
export default function JoinInstance() {
  const { addToast } = useOutletContext()
  const { t } = useTranslation('cluster')
  // status: null while unknown; blocked: the server says this instance cannot join.
  const [status, setStatus] = useState(null)
  const [problem, setProblem] = useState(null)
  const poll = usePolling(async () => {
    try {
      setStatus(await instanceJoinApi.status())
      setProblem(null)
    } catch (error) {
      setProblem({ status: error.status || 0, message: error.message || '' })
    }
  }, 3000)

  const loading = !status && !problem
  const blocked = problem && !status
  return (
    <AdminPage title={t('join.title')} supporting={t('join.supporting')} width="narrow" className="aw-page" data-testid="join-instance-page" action={<Button to="/app/nodes">{t('join.back')}</Button>}>
      {loading && <PageLoading />}
      {blocked && <Callout tone={problem.status === 503 ? 'info' : 'error'} role="alert" testId="join-blocked">{problem.message || t('join.loadFailed')}</Callout>}
      {status && (isIdle(status.state)
        ? <JoinForm status={status} addToast={addToast} onJoined={next => { setStatus(next); poll() }} />
        : <JoinedCard status={status} addToast={addToast} onChanged={next => { setStatus(next); poll() }} />)}
    </AdminPage>
  )
}

// The offer controls: a switch for lending the backends, and the two limits.
// `fields` holds the text of the numbers; `errors` names the wrong ones.
function OfferFields({ fields, onFields, errors, onSwitch, switchBusy = false }) {
  const { t } = useTranslation('cluster')
  const id = useId()
  return (
    <div className="aw-token__field" data-testid="offer-fields">
      <div className="aw-summary">
        <Switch checked={fields.enabled} onChange={onSwitch} labelledBy={`${id}-enabled`} disabled={switchBusy} testId="offer-enabled" />
        <span className="aw-label" id={`${id}-enabled`}>{t('join.offer.enabled')}</span>
      </div>
      <label className="aw-token__count" htmlFor={`${id}-loads`}>
        <span className="aw-label">{t('join.offer.maxLoads')}</span>
        <input
          id={`${id}-loads`} className="dk-input dk-input--mono" type="number" min={0} max={MAX_LOADS} step={1} inputMode="numeric"
          value={fields.max_loads} aria-invalid={errors.max_loads ? 'true' : undefined} data-testid="offer-max-loads"
          onChange={event => onFields({ ...fields, max_loads: event.target.value })}
        />
        <span className="aw-hint">{t('join.offer.maxLoadsHint', { max: MAX_LOADS })}</span>
      </label>
      <label className="aw-token__count" htmlFor={`${id}-memory`}>
        <span className="aw-label">{t('join.offer.memory')}</span>
        <input
          id={`${id}-memory`} className="dk-input dk-input--mono" type="number" min={0} max={MAX_PERCENT} step={1} inputMode="numeric"
          value={fields.memory_percent} aria-invalid={errors.memory_percent ? 'true' : undefined} data-testid="offer-memory"
          onChange={event => onFields({ ...fields, memory_percent: event.target.value })}
        />
        <span className="aw-hint">{t('join.offer.memoryHint', { max: MAX_PERCENT })}</span>
      </label>
    </div>
  )
}

function Fact({ label, children, testId }) {
  return <div><dt>{label}</dt><dd data-testid={testId}>{children}</dd></div>
}

const bytesText = n => (Number.isFinite(n) && n > 0 ? formatBytes(n) : '')

// No join yet: paste the link, check it, see what this machine offers, join.
function JoinForm({ status, addToast, onJoined }) {
  const { t } = useTranslation('cluster')
  const [link, setLink] = useState('')
  const [preview, setPreview] = useState(null)
  const [nodeName, setNodeName] = useState('')
  const [fields, setFields] = useState(offerFields(null))
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')

  const check = async () => {
    setBusy('check')
    setError('')
    setPreview(null)
    try {
      const next = await instanceJoinApi.preview(link.trim())
      setPreview(next)
      setNodeName(next.machine?.node_name || '')
      setFields(offerFields(next.offer))
    } catch (failure) {
      setError(failure.message || t('join.failed'))
    } finally {
      setBusy('')
    }
  }

  const { errors } = normaliseOffer(fields)
  const body = preview ? joinBody({ link, nodeName, fields }) : null
  const join = async () => {
    if (!body) return
    setBusy('join')
    setError('')
    try {
      const next = await instanceJoinApi.join(body)
      setLink('')
      setPreview(null)
      addToast?.(t('join.joined'), 'success')
      onJoined(next)
    } catch (failure) {
      setError(failure.message || t('join.failed'))
    } finally {
      setBusy('')
    }
  }

  const host = preview?.host
  const machine = preview?.machine
  return (
    <section className="aw-panel" data-testid="join-form">
      {status.last_error && <Callout tone="warn" testId="join-last-error">{status.last_error}</Callout>}
      <div className="aw-token__field">
        <label className="aw-label" htmlFor="join-link">{t('join.link.label')}</label>
        <textarea
          id="join-link" className="dk-input dk-input--mono" rows={3} value={link} spellCheck={false} autoComplete="off" data-testid="join-link"
          placeholder="localai://join?..." onChange={event => { setLink(event.target.value); setPreview(null); setError('') }}
        />
        <p className="aw-hint">{t('join.link.hint')}</p>
        <div><Button icon="search" busy={busy === 'check'} disabled={!link.trim() || busy === 'join'} onClick={check} data-testid="join-check">{t('join.check')}</Button></div>
      </div>
      {error && <Callout tone="error" role="alert" testId="join-error">{error}</Callout>}
      {preview && (
        <div className="aw-panel" data-testid="join-preview">
          <h2 className="aw-panel__title">{t('join.offerTitle')}</h2>
          <dl className="aw-token__facts">
            <Fact label={t('join.host.name')} testId="preview-host-name">{host.name || host.instance}</Fact>
            <Fact label={t('join.host.url')} testId="preview-host-url"><span className="dk-mono">{host.url}</span></Fact>
            {host.expires_at && <Fact label={t('join.host.expires')}>{new Date(host.expires_at).toLocaleString()}</Fact>}
          </dl>
          {host.loopback && <Callout tone="warn" testId="preview-loopback">{t('join.host.loopback')}</Callout>}
          <dl className="aw-token__facts">
            {machine?.gpu_vendor && <Fact label={t('join.machine.gpu')}>{machine.gpu_vendor}</Fact>}
            {bytesText(machine?.total_vram) && <Fact label={t('join.machine.vram')}>{bytesText(machine.total_vram)}</Fact>}
            {bytesText(machine?.total_ram) && <Fact label={t('join.machine.ram')}>{bytesText(machine.total_ram)}</Fact>}
            {machine?.unified_memory && <Fact label={t('join.machine.unified')}>{t('join.machine.unifiedYes')}</Fact>}
          </dl>
          <div className="aw-token__field">
            <label className="aw-label" htmlFor="join-node-name">{t('join.machine.nodeName')}</label>
            <input id="join-node-name" className="dk-input dk-input--mono" value={nodeName} spellCheck={false} onChange={event => setNodeName(event.target.value)} data-testid="join-node-name" />
          </div>
          <OfferFields fields={fields} onFields={setFields} errors={errors} onSwitch={enabled => setFields({ ...fields, enabled })} />
          <div className="aw-foot">
            <Button variant="primary" icon="share" busy={busy === 'join'} disabled={!body} onClick={join} data-testid="join-submit">{t('join.submit')}</Button>
          </div>
        </div>
      )}
    </section>
  )
}

const BUSY_STATES = ['connecting', 'waiting_approval', 'reconnecting', 'stopping']

// A join exists: its state, the offer controls and a way to leave.
function JoinedCard({ status, addToast, onChanged }) {
  const { t } = useTranslation('cluster')
  const [fields, setFields] = useState(() => offerFields(status.offer))
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [confirm, setConfirm] = useState(false)
  const held = JSON.stringify(status.offer || null)
  // The server's offer wins when it changes under the page.
  useEffect(() => { setFields(offerFields(JSON.parse(held))) }, [held])

  const { offer, errors } = normaliseOffer(fields)
  const dirty = offerChanged(fields, status.offer)
  const run = async (name, action, done) => {
    setBusy(name)
    setError('')
    try {
      const next = await action()
      if (done) addToast?.(done, 'success')
      onChanged(next)
    } catch (failure) {
      setError(failure.message || t('join.failed'))
    } finally {
      setBusy('')
      setConfirm(false)
    }
  }
  const save = () => offer && run('save', () => instanceJoinApi.saveOffer(offer), t('join.saved'))
  // The switch applies at once, with the limits the server already holds.
  const toggle = enabled => {
    const next = { enabled: true, max_loads: 0, memory_percent: 0, ...(status.offer || {}), enabled }
    setFields(current => ({ ...current, enabled }))
    return run('switch', () => instanceJoinApi.saveOffer(next))
  }

  const view = joinView(status)
  return (
    <section className="aw-panel" data-testid="join-status">
      <div className="aw-invite">
        <div className="aw-invite__meta">
          <StatusChip tone={stateTone(view.state)} dot testId="join-state">{t(`join.state.${view.state}`, { defaultValue: view.state })}</StatusChip>
          {BUSY_STATES.includes(view.state) && <span className="aw-hint" role="status">{t(`join.stateNote.${view.state}`)}</span>}
        </div>
        <dl className="aw-token__facts">
          {(status.name || status.url) && <Fact label={t('join.host.name')} testId="status-host-name">{status.name || status.url}</Fact>}
          {status.url && <Fact label={t('join.host.url')} testId="status-host-url"><span className="dk-mono">{status.url}</span></Fact>}
          {status.node_name && <Fact label={t('join.machine.nodeName')} testId="status-node-name"><span className="dk-mono">{status.node_name}</span></Fact>}
          {status.since && <Fact label={t('join.since')}>{new Date(status.since).toLocaleString()}</Fact>}
        </dl>
        {view.error && <Callout tone="error" role="alert" testId="join-last-error">{view.error}</Callout>}
      </div>
      <h2 className="aw-panel__title">{t('join.offerTitle')}</h2>
      <OfferFields fields={fields} onFields={setFields} errors={errors} onSwitch={toggle} switchBusy={busy === 'switch'} />
      {error && <Callout tone="error" role="alert" testId="join-error">{error}</Callout>}
      <div className="aw-foot aw-foot--split">
        <Button variant="danger" icon="log-out" disabled={Boolean(busy)} onClick={() => setConfirm(true)} data-testid="join-leave">{t('join.leave')}</Button>
        <Button variant="primary" busy={busy === 'save'} disabled={!offer || !dirty || Boolean(busy)} onClick={save} data-testid="join-save">{t('join.save')}</Button>
      </div>
      <ConfirmDialog
        open={confirm} danger title={t('join.leaveTitle')} message={t('join.leaveMessage')} confirmLabel={t('join.leave')} pending={busy === 'leave'}
        onCancel={() => setConfirm(false)} onConfirm={() => run('leave', () => instanceJoinApi.leave(), t('join.left'))}
      />
    </section>
  )
}
