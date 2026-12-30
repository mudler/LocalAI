/* eslint-disable no-unused-vars -- JSX imports */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, LoadError, SkeletonRows, StatusChip, Switch } from '../ui'
import { replicationApi } from '../../utils/api'
import { formatBytes } from '../../utils/format'
import './replication.css'

const hasDate = value => value && !value.startsWith('0001')
const date = value => hasDate(value) ? new Date(value).toLocaleString() : '—'

// The server reports a bounded set of sanitized reasons. Unknown errors
// (including responses from a newer server) use the generic recovery hint.
const failureKeys = {
  'incompatible format': 'format',
  'missing object': 'object',
  'integrity check failed': 'integrity',
  'invalid capture': 'capture',
  'permission denied': 'permission',
  'source file missing': 'source',
  timeout: 'timeout',
  'dataset discovery failed': 'discovery',
  'invalid saved replication policy': 'policy',
  'cannot persist replication progress': 'progress',
  'cannot publish recovery set': 'activation',
  'cannot reach receiver': 'connection',
  'receiver rejected pairing token': 'pairing',
  'cannot capture SQLite WAL': 'wal',
}

const reason = (t, message) => Object.hasOwn(failureKeys, message) ? t('errors.' + failureKeys[message]) : t('failed')

function Toggle({ label, checked, onChange, disabled }) {
  return (
    <div className="replication-toggle">
      <span>{label}</span>
      <Switch label={label} checked={checked} disabled={disabled} onChange={onChange} />
    </div>
  )
}

function Seconds({ label, value, onChange, min = 0, max = 86400 }) {
  return (
    <label className="replication-field">
      <span>{label}</span>
      <input className="dk-input" type="number" min={min} max={max} required value={value}
        onChange={e => onChange(e.target.value === '' ? '' : e.target.valueAsNumber)} />
    </label>
  )
}

function History({ dataset, t }) {
  const [points, setPoints] = useState(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState(null)
  async function load() {
    setLoading(true)
    setError(null)
    try { setPoints(await replicationApi.history(dataset) || []) }
    catch (e) { setError(e) }
    finally { setLoading(false) }
  }
  return (
    <div className="replication-history">
      <Button variant="secondary" size="sm" type="button" disabled={loading} onClick={load}>{t('history')}</Button>
      {error && <LoadError error={error} onRetry={load} />}
      {points && (points.length
        ? <ol>{points.map(p => (
          <li key={p.id}>
            <time>{date(p.created)}</time> · {formatBytes(p.bytes)} · {p.format} v{p.version}
            {p.pinned && <StatusChip tone="accent" label={t('pinned')} />}
            <code>{p.id}</code>
          </li>
        ))}</ol>
        : <p className="text-note">{t('none')}</p>)}
    </div>
  )
}

function Dataset({ row, policy, onChange, t, focus, enabled }) {
  const { receipt, last_error: error } = row
  const off = policy.mode === 'off'
  const active = !off && enabled && row.policy.mode === policy.mode
  const state = !active ? 'off' : error ? 'failed' : row.running ? 'running' : receipt ? 'verified' : row.position ? 'external' : 'pending'
  const tone = { verified: 'ok', failed: 'error', running: 'accent', pending: 'warn' }[state] || 'idle'
  const name = row.id.startsWith('core.') ? t('names.' + row.id.slice(5), { defaultValue: row.name }) : row.name
  const badge = state === 'verified' && receipt.mode === 'inventory' ? t('modes.inventory') : t('states.' + state)
  const changeMode = mode => onChange({ mode, required: !['off', 'inventory'].includes(mode) && policy.required })
  return (
    <details className="replication-data" open={focus || undefined} data-testid={'replication-' + row.id}>
      <summary>
        <span className="replication-name">
          <strong>{name}</strong>
          <span className="text-meta">{t('modes.' + policy.mode)}{!off && policy.continuous && ' · ' + t('continuous')}{policy.required && ' · ' + t('required')}</span>
        </span>
        <span className="text-meta" title={t('lastConfirmed')}>{active && date(row.last_success)}</span>
        <StatusChip tone={tone} label={badge} />
      </summary>
      <div className="replication-body">
        <div className="text-meta">{row.id} · {row.adapter} · v{row.version}</div>
        {error && active && <Callout tone="error">{reason(t, error)}</Callout>}
        <div className="replication-grid">
          <label className="replication-field">
            <span>{t('mode')}</span>
            <span className="dk-select-wrap">
              <select className="dk-select" value={policy.mode} onChange={e => changeMode(e.target.value)}>
                {row.modes.map(mode => <option key={mode} value={mode}>{t('modes.' + mode)}</option>)}
              </select>
            </span>
          </label>
          {!off && <Seconds label={t(policy.continuous ? 'rescan' : 'interval')} min={1} value={policy.interval_seconds} onChange={interval_seconds => onChange({ interval_seconds })} />}
          {!off && policy.mode !== 'external' && <Seconds label={t('retention')} max={36500} value={policy.retention_days} onChange={retention_days => onChange({ retention_days })} />}
        </div>
        {!off && <Toggle label={t('continuous')} checked={!!policy.continuous} onChange={continuous => onChange({ continuous })} />}
        {!off && policy.continuous && <span className="text-note">{t(policy.mode === 'external' ? 'monitorHint' : 'continuousHint')}</span>}
        {policy.mode === 'inventory' && <Callout>{t('inventory')}</Callout>}
        {policy.mode === 'selected' && (
          <label className="replication-field">
            <span>{t('paths')}</span>
            <textarea className="dk-textarea dk-input--mono" required rows={3}
              value={(policy.paths || []).join('\n')} onChange={e => onChange({ paths: e.target.value.split('\n') })} />
          </label>
        )}
        {!off && policy.mode !== 'inventory' && <Toggle label={t('required')} checked={policy.required} onChange={required => onChange({ required })} />}
        {row.dependencies?.length > 0 && <span className="text-note">{t('depends')} {row.dependencies.join(', ')}</span>}
        {row.position && <code>WAL {row.position}</code>}
        {receipt && active && (
          <div className="text-note">
            {t('lastVerified')} {date(receipt.verified)} · {formatBytes(receipt.bytes)} · {t('sent')} {formatBytes(row.sent)}
            {receipt.sqlite_streams > 0 && <p>{t('streams')} · {receipt.sqlite_streams}</p>}
            {receipt.references > 0 && <p>{t('references')} {receipt.references}</p>}
            {receipt.skipped_links > 0 && <Callout tone="warn">{t('links')} {receipt.skipped_links}</Callout>}
          </div>
        )}
        {policy.mode !== 'external' && <History dataset={row.id} t={t} />}
      </div>
    </details>
  )
}

export default function ReplicationSection({ addon }) {
  const { t } = useTranslation('admin', { keyPrefix: 'replication' })
  const [status, setStatus] = useState(null)
  const [draft, setDraft] = useState(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const [message, setMessage] = useState('')
  const [reload, setReload] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    let timer
    async function poll() {
      if (document.hidden) {
        timer = setTimeout(poll, 5000)
        return
      }
      try {
        const next = await replicationApi.status({ signal: controller.signal })
        if (!controller.signal.aborted) {
          setStatus(next)
          setError(null)
          if (!next.configured) return
        }
      } catch (e) {
        if (!controller.signal.aborted) setError(e)
      }
      if (!controller.signal.aborted) timer = setTimeout(poll, 5000)
    }
    poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [reload])

  const refresh = () => setReload(n => n + 1)
  if (!status && error) return <LoadError error={error} onRetry={refresh} />
  if (!status) return <SkeletonRows rows={4} />
  if (!status.configured) return (
    <Callout title={t('setup')}>
      <p>{t('setupBody')}</p>
      <code>local-ai replication init --token-file /private/pair.key</code><br />
      <code>local-ai replication serve --root /private/replica --token-file /private/pair.key</code>
      <p>LOCALAI_REPLICATION_URL · LOCALAI_REPLICATION_TOKEN_FILE</p>
    </Callout>
  )

  const settings = draft?.settings || status.settings
  const change = patch => {
    setDraft({ revision: draft?.revision ?? status.revision, settings: { ...settings, ...patch } })
    setMessage('')
  }
  const update = (id, patch) => change({ policies: { ...settings.policies, [id]: { ...settings.policies[id], ...patch } } })
  const conflict = draft && draft.revision !== status.revision
  const rows = status.datasets || []
  const missing = rows.flatMap(row => {
    if (settings.policies[row.id]?.mode === 'off') return []
    return (row.dependencies || [])
      .filter(id => !settings.policies[id] || settings.policies[id].mode === 'off')
      .map(dep => ({ id: row.id, dep }))
  })
  const waiting = status.settings.enabled && status.settings.protect_writes &&
    (status.error || rows.some(row => row.policy.required && row.last_error))
  async function submit(action) {
    if (busy || (action === 'save' && (!draft || conflict || missing.length))) return
    setBusy(true)
    setMessage('')
    try {
      if (action === 'save') {
        const policies = Object.fromEntries(Object.entries(settings.policies).map(([id, p]) => [
          id, { ...p, paths: p.mode === 'selected' ? p.paths?.map(path => path.trim()).filter(Boolean) : undefined },
        ]))
        const next = await replicationApi.configure({ ...draft, settings: { ...settings, policies } })
        setDraft(null)
        setStatus(next)
        setMessage('saved')
      } else {
        await replicationApi.run(action)
        setMessage('queued')
      }
      refresh()
    } catch {
      setMessage('failed')
      refresh()
    }
    finally { setBusy(false) }
  }

  const match = row => addon && (row.id === 'addons.' + addon || row.id.startsWith('addons.' + addon + '.'))
  const sorted = addon ? [...rows.filter(match), ...rows.filter(row => !match(row))] : rows
  return (
    <form className="replication" onSubmit={e => { e.preventDefault(); submit('save') }}>
      {status.write_blocked && <Callout tone="error" role="alert">{t('blocked')}</Callout>}
      {!status.write_blocked && waiting && <Callout tone="warn" role="alert">{t('graceWarning')}</Callout>}
      {(error || status.error) && <Callout tone="warn">{reason(t, status.error)}</Callout>}
      {status.settings.enabled && (
        <div className="text-note" data-testid="replication-activation">
          {hasDate(status.last_activation)
            ? <>{t('activated')} <time dateTime={status.last_activation}>{date(status.last_activation)}</time></>
            : t('activationPending')}
        </div>
      )}
      <Toggle label={t('enabled')} checked={settings.enabled} onChange={enabled => change({ enabled })} />
      <Callout tone="info">{t('trust')}</Callout>
      <Toggle label={t('protect')} checked={settings.protect_writes} onChange={protect_writes => change({ protect_writes })} />
      <div className="replication-grid">
        {settings.protect_writes && <Seconds label={t('grace')} max={604800} value={settings.grace_seconds} onChange={grace_seconds => change({ grace_seconds })} />}
        <Seconds label={t('verifyHours')} max={8760} value={settings.verify_hours} onChange={verify_hours => change({ verify_hours })} />
      </div>
      <div className="replication-actions">
        <Button type="button" variant="secondary" disabled={!status.settings.enabled || busy || !!draft} onClick={() => submit('sync')}>{t('sync')}</Button>
        <Button type="button" variant="secondary" disabled={!status.settings.enabled || busy || !!draft} onClick={() => submit('verify')}>{t('verify')}</Button>
        {message && <span role="status" className={message === 'failed' ? 'tone-error' : 'text-note'}>{t(message)}</span>}
      </div>
      <div>
        {sorted.map(row => <Dataset key={row.id} row={row} t={t} enabled={status.settings.enabled} policy={settings.policies[row.id] || row.policy} focus={match(row)} onChange={patch => update(row.id, patch)} />)}
      </div>
      {draft && (
        <div className="replication-actions replication-save">
          {conflict && <Callout tone="warn">{t('conflict')}</Callout>}
          {missing.length > 0 && (
            <Callout tone="warn" role="alert">
              {missing.map(({ id, dep }) => <div key={id + '/' + dep}>{id} · {t('needs')} {dep}</div>)}
            </Callout>
          )}
          <Button type="button" variant="secondary" disabled={busy} onClick={() => { setDraft(null); setMessage('') }}>{t('discard')}</Button>
          <Button type="submit" disabled={busy || conflict || missing.length > 0}>{t('save')}</Button>
        </div>
      )}
    </form>
  )
}
