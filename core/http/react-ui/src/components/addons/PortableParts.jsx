// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- this config does not count JSX references */
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../context/AuthContext'
import { useUserMap } from '../../hooks/useUserMap'
import { chatAgentsApi } from '../../utils/api.js'
import Icon from '../Icon'
import { Button, Callout, Tag } from '../ui'
import { StateChip } from './AddonBits'
import { formatFileSize, maxArchive, passphraseLevel } from './portableState.js'

// The parts of the portable backup panel. Each one is a plain control of the
// kit or a small arrangement of them; none talks to the owner.

// One numbered step of the export or the import: a number, a title, a hint
// and the controls. The number is decoration, so the order is also the DOM order.
export function Step({ n, title, hint, children, testId }) {
  return (
    <div className="ao-pt-step" data-testid={testId}>
      <span className="ao-pt-step__n" aria-hidden="true">{n}</span>
      <div className="ao-pt-step__body">
        <h3 className="ao-pt-step__title">{title}</h3>
        {hint && <p className="ao-pt-step__hint">{hint}</p>}
        {children}
      </div>
    </div>
  )
}

function Tags({ label, ids, tone = 'neutral', icon }) {
  if (!ids?.length) return null
  return (
    <div className="ao-pt-notes">
      <span className="ao-pt-notes__label">{label}</span>
      {ids.map(id => <Tag key={id} tone={tone} icon={icon} mono>{id}</Tag>)}
    </div>
  )
}

// An add-on of the export list or of an archive: name and version, its state,
// what it requires and what the file leaves out. `checked` is undefined for a
// row that is not a choice (one add-on, or the contents of an archive).
export function AddonItem({ item, record, checked, onChange, disabled, missing = [], hint }) {
  const { t } = useTranslation('addons')
  const choice = checked !== undefined
  const name = record?.title || item.id
  const body = (
    <span className="ao-pt-addon__name">
      <strong>{name}</strong>
      {name !== item.id && <span className="ao-pt-addon__id">{item.id}</span>}
      {item.version && <Tag mono>{item.version}</Tag>}
      {item.format && <Tag title={t('manage.dataFormat')}>{`${t('manage.dataFormat')} ${item.format}`}</Tag>}
    </span>
  )
  return (
    <div className="ao-pt-addon" data-unsupported={item.unsupported ? 'true' : undefined} data-selected={checked ? 'true' : undefined} data-addon={item.id}>
      <div className="ao-pt-addon__head">
        {choice ? (
          <label className="ao-pt-addon__pick">
            <input type="checkbox" className="dk-check" checked={checked} disabled={disabled} onChange={e => onChange(e.target.checked)} />
            {body}
          </label>
        ) : body}
        {record && <StateChip app={record} />}
      </div>
      <Tags label={t('portable.requires')} ids={item.dependencies} icon="link" />
      <Tags label={t('portable.omitted')} ids={item.omissions} icon="ban" />
      {missing.length > 0 && <p className="ao-pt-note" data-tone="warn">{t('portable.depsMissing', { ids: missing.join(', ') })}</p>}
      {hint && !item.unsupported && <p className="ao-pt-note">{hint}</p>}
      {item.unsupported && <p className="ao-pt-note" data-tone="error"><Icon name="ban" /> {item.unsupported}</p>}
    </div>
  )
}

// The passphrase, hidden by default, with a show button and a length hint.
// The only rule is the length; the bar tells how far past it the person is.
export function PassphraseField({ value, onChange, disabled, hint, strength = true }) {
  const { t } = useTranslation('addons')
  const id = useId()
  const [shown, setShown] = useState(false)
  const s = passphraseLevel(value)
  const say = s.key === 'short' ? t('portable.strength.short', { count: s.length }) : t(`portable.strength.${s.key}`)
  return (
    <div className="ao-pt-field">
      <label className="ao-pt-field__label" htmlFor={id}>{t('portable.password')}</label>
      <div className="ao-pt-pass">
        <input id={id} className="dk-input ao-pt-pass__input" type={shown ? 'text' : 'password'} autoComplete="new-password" spellCheck={false}
          autoCapitalize="off" value={value} disabled={disabled} aria-describedby={`${id}-hint`} onChange={e => onChange(e.target.value)} />
        <Button size="sm" variant="ghost" icon={shown ? 'eye-off' : 'eye'} aria-pressed={shown} disabled={disabled} onClick={() => setShown(!shown)}>
          {shown ? t('portable.hide') : t('portable.show')}
        </Button>
      </div>
      <div className="ao-pt-meter" data-level={strength ? s.level : undefined} id={`${id}-hint`}>
        {strength && (
          <>
            <span className="ao-pt-meter__bars" aria-hidden="true"><i /><i /><i /></span>
            <span className="ao-pt-meter__say" data-level={s.level}>{say}</span>
          </>
        )}
        {hint && <span className="ao-pt-meter__hint">{hint}</span>}
      </div>
    </div>
  )
}

// The archive file: a drop target that is also a real file input, so the
// keyboard and a screen reader get the browser's own control.
export function FileDrop({ file, onFile, disabled }) {
  const { t } = useTranslation('addons')
  const [over, setOver] = useState(false)
  const input = useRef(null)
  const tooLarge = file?.size > maxArchive
  function drop(e) {
    e.preventDefault()
    setOver(false)
    if (!disabled && e.dataTransfer.files?.[0]) onFile(e.dataTransfer.files[0])
  }
  return (
    <div className="ao-pt-fieldwrap">
      <label className="ao-pt-drop" data-over={over || undefined} data-filled={file ? 'true' : undefined} data-invalid={tooLarge || undefined} data-disabled={disabled || undefined}
        onDragOver={e => { e.preventDefault(); if (!disabled) setOver(true) }} onDragLeave={() => setOver(false)} onDrop={drop}>
        <input ref={input} className="ao-pt-drop__input" type="file" aria-label={t('portable.file')} disabled={disabled}
          onChange={e => { onFile(e.target.files[0] || null) }} />
        <Icon name={file ? 'file' : 'cloud-upload'} className="ao-pt-drop__icon" />
        <span className="ao-pt-drop__text">
          {file ? (
            <>
              <strong className="ao-pt-drop__name">{file.name}</strong>
              <span className="ao-pt-drop__meta">{formatFileSize(file.size)} · {t('portable.dropChange')}</span>
            </>
          ) : (
            <>
              <strong>{t('portable.dropTitle')}</strong>
              <span className="ao-pt-drop__meta">{t('portable.limit')}</span>
            </>
          )}
        </span>
      </label>
      {tooLarge && <p className="ao-pt-note" data-tone="error" role="alert">{t('portable.limit')}</p>}
    </div>
  )
}

// The operator may know an ID outside the visible directory. Suggestions
// never grant access or replace the destination's policy check.
export function UserChoices({ list }) {
  const users = useUserMap()
  const { authEnabled } = useAuth()
  return (
    <datalist id={list}>
      {!authEnabled && <option value="local-owner" />}
      {Object.entries(users).map(([id, user]) => <option key={id} value={id}>{user.name}</option>)}
    </datalist>
  )
}

export function AgentChoices({ list }) {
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

// One source ID of the archive and the destination ID the person names for it.
export function MappingRow({ kind, source, value, list, onChange }) {
  const { t } = useTranslation('addons')
  return (
    <div className="ao-pt-map" data-kind={kind}>
      <span className="ao-pt-map__src">
        <Icon name={kind === 'users' ? 'user' : 'robot'} />
        <span className="ao-pt-map__kind">{t(`portable.${kind === 'users' ? 'userKind' : 'agentKind'}`)}</span>
        <code className="ao-pt-map__id">{source}</code>
      </span>
      <Icon name="arrow-right" className="ao-pt-map__arrow" />
      <input className="dk-input" list={list} autoComplete="off" spellCheck={false} value={value}
        placeholder={t('portable.destination')} aria-label={`${t(`portable.${kind}`)} ${source}`} onChange={e => onChange(e.target.value)} />
    </div>
  )
}

// The connectors the restore holds paused, as the steps that end it. The
// handoff is its own request, so the person does it after the check.
export function Handoff({ pending, resume, busy }) {
  const { t } = useTranslation('addons')
  const [stopped, setStopped] = useState(false)
  const id = useId()
  return (
    <Callout tone="warn" icon="pause" className="ao-pt-handoff" testId="portable-handoff">
      <div className="ao-pt-handoff__body">
        <strong className="ao-pt-handoff__title">{t('portable.handoffTitle')}</strong>
        <p className="ao-pt-handoff__paused">{t('portable.paused')} {pending.paused.map(p => <Tag key={p} mono>{p}</Tag>)}</p>
        <p className="ao-pt-handoff__intro">{t('portable.handoffIntro')}</p>
        <ol className="ao-pt-handoff__steps">
          <li>{t('portable.handoff1')}</li>
          <li>{t('portable.handoff2')}</li>
          <li>{t('portable.handoff3')}</li>
        </ol>
        {pending.blockers?.map((message, i) => (
          <Callout key={i} tone="error" role="alert">{message}</Callout>
        ))}
        <label className="ao-pt-check" htmlFor={id}>
          <input id={id} className="dk-check" type="checkbox" checked={stopped} onChange={e => setStopped(e.target.checked)} />
          {t('portable.stopped')}
        </label>
        <div className="ao-pt-handoff__act">
          <Button size="sm" variant="primary" icon="play" busy={busy} disabled={!stopped} onClick={() => resume(pending.restore_id)}>{t('portable.resume')}</Button>
        </div>
      </div>
    </Callout>
  )
}
