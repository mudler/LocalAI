/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import LoadingSpinner from '../LoadingSpinner'
import SchemaFields from './SchemaFields'
import Versions from './Versions'
import { useWellKnown, loadSchema } from '../../hooks/useWellKnown'
import { fieldsFromSchema, checkField, changedValues, editMeetsChange, parseSource, sourceText, wellKnownProblem, WELL_KNOWN_FILES } from '../../utils/wellKnown'
import { accentContrast } from './contrast'
import './wellKnown.css'
import { Tag } from '../ui'

// shown is a value as the conflict note lists it: text as it is, an object as JSON.
function shown(v) {
  if (v === undefined || v === null) return ''
  return typeof v === 'object' ? JSON.stringify(v) : String(v)
}

function timeLabel(d, locale) {
  try { return d.toLocaleTimeString(locale, { hour: 'numeric', minute: '2-digit' }) } catch { return '' }
}

// ProblemDetails holds what the server said about a failed save or a broken
// file (field paths, raw messages) under a collapsed Details, so the note
// itself says what happened in plain words.
export function ProblemDetails({ errors }) {
  const { t } = useTranslation('workspace')
  if (!errors || errors.length === 0) return null
  return (
    <details className="wk-details">
      <summary>{t('wellKnown.details')}</summary>
      <ul>{errors.map(e => <li key={e}><code>{e}</code></li>)}</ul>
    </details>
  )
}

// StoredIn is the line of a setting's history: its Versions (versionsOf names
// the setting) or a plain revert to the previous one. It does not name the
// file behind the setting: a person changes settings here, not files; the
// Files page shows the file to whoever looks for it. file only keys the test id.
export function StoredIn({ file, onRevert, canRevert, busy, versionsOf, onReverted, badge }) {
  const { t } = useTranslation('workspace')
  if (!badge && !versionsOf && !onRevert) return null
  return (
    <div className="wk-meta">
      {badge}
      {versionsOf && <Versions name={versionsOf} onReverted={onReverted} disabled={busy} />}
      {!versionsOf && onRevert && (
        <button type="button" className="wk-linkbtn" onClick={onRevert} disabled={!canRevert || busy} data-testid={`wk-revert-${file.split('/').pop()}`}>
          <Icon name="undo" /> {t('wellKnown.revert')}
        </button>
      )}
    </div>
  )
}

// FileFooter is the line under a settings editor that names its file, with
// Source and a revert to the previous version. Every editor of a settings
// file draws the same line. The path is shown as data, never as part of the
// translated copy, so the copy names no file. children go after the path
// (a saved time, for example); sourceOpen, when given, marks Source as a
// toggle, and sourceLabel replaces its label (Form, while the source shows);
// extra goes after Revert (a reset, for example).
export function FileFooter({ name, file, onSource, sourceOpen, sourceLabel, onRevert, canRevert, extra, children }) {
  const { t } = useTranslation('workspace')
  return (
    <footer className="wk-stored" data-testid={`wk-stored-${name}`}>
      <Icon name="file" />
      <span>{t('wellKnown.storedIn')} <code>{file}</code></span>
      {children}
      <span className="wk-stored__acts">
        <button type="button" className="wk-linkbtn" onClick={onSource} aria-expanded={sourceOpen} data-testid={`wk-stored-source-${name}`}>{sourceLabel || t('wellKnown.source.label')}</button>
        <span aria-hidden="true">·</span>
        <button type="button" className="wk-linkbtn" onClick={onRevert} disabled={!canRevert} data-testid={`wk-stored-revert-${name}`}>{t('wellKnown.revert')}</button>
        {extra && <><span aria-hidden="true">·</span>{extra}</>}
      </span>
    </footer>
  )
}

// WellKnownCard edits one well-known file: a form drawn from its schema, a
// Source view of the raw JSON with the same validation, the file name with
// a revert to the previous version, and the answer to a conflict.
//
//   prefill(doc)  -> { values, notes }: values to show for keys the file does
//                    not have (they are saved with the next Save), and the
//                    line under such a field
//   onSaved(doc)  after a save or a revert
//   only, omit    the keys of the schema the form shows (a tab that edits a
//                 part of a file); the other keys are never sent, so a save
//                 keeps them
//   footer        a line under the form that names the file, with Source and
//                 a revert to the previous version
export default function WellKnownCard({ name, title, lede, prefill, options, onSaved, onChange, testId, only, omit, footer = false, children }) {
  const { t, i18n } = useTranslation('workspace')
  const wk = useWellKnown(name)
  const { doc } = wk
  const [schema, setSchema] = useState(null)
  const [schemaError, setSchemaError] = useState(null)
  const [values, setValues] = useState({})
  const [dirty, setDirty] = useState(false)
  const [mode, setMode] = useState('form')
  const [source, setSource] = useState('')
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState(null) // { message, errors }
  const [conflict, setConflict] = useState(null)
  const [savedAt, setSavedAt] = useState(null)
  const baseRef = useRef({})
  // The version the form's values came from. An edit is saved from it, not
  // from the newest version the change feed brought in meanwhile, so a change
  // by someone else while editing is a conflict and not lost.
  const baseVersion = useRef(0)

  useEffect(() => {
    let live = true
    loadSchema(name).then(s => { if (live) setSchema(s) }).catch(e => { if (live) setSchemaError(e) })
    return () => { live = false }
  }, [name])

  const fields = useMemo(() => fieldsFromSchema(schema).filter(f => (!only || only.includes(f.key)) && !(omit || []).includes(f.key)), [schema, only, omit])
  // fileData is what the file holds: the server marks the values it filled in
  // itself (the account's name) as prefilled, and those are not in the file.
  const fileData = useMemo(() => {
    const d = { ...(doc?.data || {}) }
    for (const k of Object.keys(doc?.prefilled || {})) delete d[k]
    return d
  }, [doc])
  const filled = useMemo(() => {
    const out = { values: {}, notes: {} }
    for (const [k, from] of Object.entries(doc?.prefilled || {})) {
      out.values[k] = doc.data[k]
      out.notes[k] = t(`wellKnown.from.${from}`, { defaultValue: from })
    }
    if (prefill && doc) {
      const p = prefill(doc, fileData)
      for (const [k, v] of Object.entries(p.values || {})) {
        if (fileData[k] === undefined || fileData[k] === '') { out.values[k] = v; out.notes[k] = p.notes?.[k] || out.notes[k] }
      }
    }
    return out
  }, [prefill, doc, fileData, t])

  // Take the file's values whenever it changes and the form holds no edit of
  // its own, so a change by the assistant shows at once.
  useEffect(() => {
    if (!doc || dirty) return
    baseRef.current = fileData
    baseVersion.current = doc.version ?? 0
    setValues({ ...fileData, ...filled.values })
    setSource(sourceText(fileData))
  }, [doc, fileData, filled, dirty])

  useEffect(() => { onChange?.(values) }, [values, onChange])

  const set = (k, v) => { setValues(prev => ({ ...prev, [k]: v })); setDirty(true); setProblem(null) }

  const pending = useMemo(() => changedValues(fields, baseRef.current, values), [fields, values])
  // A value the form already knows is wrong is not sent: a broken
  // placeholder (the server refuses it too) or an accent that would be too
  // faint on the page (the server cannot know the theme, so the form checks).
  const blocked = useMemo(() => fields.some(f => {
    if (!(f.key in pending)) return false
    if (checkField(f, values[f.key])) return true
    if (f.contrast) return accentContrast(values[f.key], values.theme, values.palette)?.ok === false
    return false
  }), [fields, pending, values])
  const canSave = mode === 'source' ? dirty : Object.keys(pending).length > 0 && !blocked

  const done = (d) => {
    setDirty(false)
    setConflict(null)
    setProblem(null)
    setSavedAt(new Date())
    onSaved?.(d)
  }

  const save = async () => {
    setBusy(true)
    setProblem(null)
    try {
      let d
      if (mode === 'source') {
        const parsed = parseSource(source)
        if (parsed.error) { setProblem({ message: t(`wellKnown.source.${parsed.error}`), errors: parsed.detail ? [parsed.detail] : [] }); return }
        d = await wk.save(parsed.value, { replace: true, version: baseVersion.current })
      } else {
        d = await saveOnTop(pending)
      }
      done(d)
    } catch (e) {
      if (e.conflict) setConflict(e.current)
      else setProblem(wellKnownProblem(e, t))
    } finally {
      setBusy(false)
    }
  }

  // saveOnTop saves the form's changes from the version they started on.
  // When the file changed meanwhile only in keys this edit leaves alone (a
  // pinned page next to an Appearance edit of ui.json), the edit goes on top
  // of the newer file once; when the other writer changed one of the same
  // keys, the conflict is the person's to answer.
  const saveOnTop = async (values) => {
    try {
      return await wk.save(values, { version: baseVersion.current })
    } catch (e) {
      if (!e.conflict) throw e
      const theirs = { ...(e.current.data || {}) }
      for (const k of Object.keys(e.current.prefilled || {})) delete theirs[k]
      if (editMeetsChange(values, baseRef.current, theirs)) throw e
      return wk.save(values, { version: e.current.version ?? 0 })
    }
  }

  // Keep mine: take the newer version as the base and save the edit on it.
  const keepMine = async () => {
    const cur = conflict
    setConflict(null)
    baseRef.current = cur?.data || {}
    setBusy(true)
    try {
      const d = mode === 'source'
        ? await wk.save(parseSource(source).value || {}, { replace: true, version: cur?.version ?? 0 })
        : await wk.save(changedValues(fields, cur?.data || {}, values), { version: cur?.version ?? 0 })
      done(d)
    } catch (e) {
      if (e.conflict) setConflict(e.current)
      else setProblem(wellKnownProblem(e, t))
    } finally { setBusy(false) }
  }
  const useTheirs = async () => { setConflict(null); setDirty(false); await wk.reload() }

  const revert = async () => {
    setBusy(true)
    try { done(await wk.revert()) } catch (e) { setProblem(wellKnownProblem(e, t)) } finally { setBusy(false) }
  }

  const file = WELL_KNOWN_FILES[name] || `${name}.json`
  // seen is LocalAI's own record of what it showed (the server and the pages
  // write it into user.json), so a file that holds nothing else has no value
  // the person saved.
  const unsaved = doc && (!doc.exists || Object.keys(fileData).every(k => k === 'seen'))
  const status = (() => {
    if (savedAt) return t('wellKnown.savedAt', { time: timeLabel(savedAt, i18n.language) })
    if (unsaved && Object.keys(filled.values).length > 0) return t('wellKnown.notSavedPrefilled')
    if (unsaved) return t('wellKnown.notSaved')
    return ''
  })()

  return (
    <section className="wk-card" data-testid={testId || `wk-card-${name}`} aria-labelledby={`wk-${name}-title`}>
      <header className="wk-card__head">
        <div className="wk-card__titles">
          <h2 id={`wk-${name}-title`}>{title}</h2>
          {lede && <p>{lede}</p>}
        </div>
        <div className="dk-segmented wk-modes" role="radiogroup" aria-label={t('wellKnown.view')}>
          <button type="button" role="radio" aria-checked={mode === 'form'} className="dk-seg" onClick={() => setMode('form')}>{t('wellKnown.form')}</button>
          <button type="button" role="radio" aria-checked={mode === 'source'} className="dk-seg" data-testid={`wk-source-${name}`} onClick={() => { setSource(dirty && mode === 'form' ? sourceText({ ...fileData, ...values }) : source); setMode('source') }}>{t('wellKnown.source.label')}</button>
        </div>
      </header>
      <StoredIn
        file={file} versionsOf={name} busy={busy}
        onReverted={(d) => { wk.reload(); done(d) }}
        badge={doc && !doc.valid ? <Tag tone="error" testId={`wk-badge-invalid-${name}`}>{t('discovery.versions.invalidBadge')}</Tag> : null}
      />

      {wk.error && !doc && (
        <div className="wk-note wk-note--error" role="alert"><Icon name="alert-circle" /><div><p>{t('wellKnown.loadFailed')}</p><ProblemDetails errors={[wk.error.message]} /></div></div>
      )}
      {schemaError && <div className="wk-note wk-note--error" role="alert"><Icon name="alert-circle" /><div><p>{t('wellKnown.loadFailed')}</p><ProblemDetails errors={[schemaError.message]} /></div></div>}
      {doc && !doc.valid && (
        <div className="wk-note wk-note--warn" role="status" data-testid={`wk-invalid-${name}`}>
          <Icon name="warning" />
          <div>
            <p>{doc.fallback ? t('wellKnown.invalidFallback') : t('wellKnown.invalid')}</p>
            <ProblemDetails errors={doc.errors} />
            {doc.fallback && (
              <div className="wk-actions">
                <button type="button" className="wk-linkbtn" onClick={revert} disabled={busy} data-testid={`wk-revert-${file.split('/').pop()}`}>
                  <Icon name="undo" /> {t('discovery.versions.revertGood')}
                </button>
              </div>
            )}
          </div>
        </div>
      )}
      {conflict && (
        <div className="wk-note wk-note--warn" role="alert" data-testid={`wk-conflict-${name}`}>
          <Icon name="swap" />
          <div>
            <p>{t('wellKnown.conflict')}</p>
            <dl className="wk-diff">
              {fields.filter(f => JSON.stringify((conflict.data || {})[f.key] ?? null) !== JSON.stringify(values[f.key] ?? null)).map(f => (
                <div key={f.key}><dt>{t(`wellKnown.fields.${name}.${f.key}.label`, { defaultValue: f.label })}</dt><dd>{shown((conflict.data || {})[f.key])}</dd></div>
              ))}
            </dl>
            <div className="wk-actions">
              <button type="button" className="dk-btn dk-btn--sm dk-btn--secondary" onClick={useTheirs}>{t('wellKnown.useTheirs')}</button>
              <button type="button" className="dk-btn dk-btn--sm dk-btn--primary" onClick={keepMine}>{t('wellKnown.keepMine')}</button>
            </div>
          </div>
        </div>
      )}

      {!doc && !wk.error ? (
        <div className="wk-loading"><LoadingSpinner size="sm" /></div>
      ) : (
        <form className="wk-form" onSubmit={(e) => { e.preventDefault(); if (canSave && !busy) save() }}>
          {mode === 'form' ? (
            <div className="wk-fields">
              <SchemaFields name={name} fields={fields} values={values} onChange={set} notes={filled.notes} options={options} disabled={busy} />
              {children}
            </div>
          ) : (
            <div className="dk-field">
              <label className="dk-label" htmlFor={`wk-${name}-source`}>{t('wellKnown.source.label')}</label>
              <textarea
                id={`wk-${name}-source`} className="dk-input dk-textarea dk-mono wk-source" spellCheck={false} value={source}
                data-testid={`wk-source-text-${name}`}
                onChange={e => { setSource(e.target.value); setDirty(true); setProblem(null) }}
              />
              <p className="dk-hint">{t('wellKnown.source.hint')}</p>
            </div>
          )}
          {problem && (
            <div className="wk-note wk-note--error" role="alert" data-testid={`wk-problem-${name}`}>
              <Icon name="alert-circle" />
              <div>
                <p>{problem.message}</p>
                <ProblemDetails errors={problem.errors} />
              </div>
            </div>
          )}
          <div className="wk-actions">
            <button type="submit" className="dk-btn dk-btn--primary" disabled={!canSave || busy} data-testid={`wk-save-${name}`}>
              {busy ? <LoadingSpinner size="sm" /> : <Icon name="save" />} {t('wellKnown.save')}
            </button>
            {status && <span className="wk-status" role="status">{status}</span>}
            {blocked && mode === 'form' && <span className="wk-status" role="status" data-testid={`wk-blocked-${name}`}>{t('wellKnown.blocked')}</span>}
          </div>
        </form>
      )}
      {footer && (
        <FileFooter
          name={name} file={file} onRevert={revert} canRevert={!busy && !!doc?.exists}
          onSource={() => { setSource(sourceText({ ...fileData, ...(dirty ? values : {}) })); setMode('source') }}
        />
      )}
    </section>
  )
}
