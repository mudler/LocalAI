/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { modelsApi } from '../utils/api'
import { needsBaseConfig } from '../utils/gallerySimulator'
import { Button, Page, PageHeader, Tag } from '../components/ui'
import './gallery-simulator.css'

// A small entry to start from. The file address is a placeholder: turn the
// probe on and the simulator reports it as unreachable.
const SAMPLE = `name: my-model
description: An example entry
urls:
  - https://huggingface.co/example/my-model
license: apache-2.0
url: github:mudler/LocalAI/gallery/chatml.yaml@master
files:
  - filename: my-model.Q4_K_M.gguf
    uri: https://huggingface.co/example/my-model/resolve/main/my-model.Q4_K_M.gguf
    sha256: 0000000000000000000000000000000000000000000000000000000000000000
`

const PROBE_TONE = { reachable: 'ok', unreachable: 'error', blocked: 'warn', skipped: 'neutral' }

function IssueList({ issues, t }) {
  if (!issues || issues.length === 0) return <p>{t('simulator.noIssues')}</p>
  return (
    <ul className="gsim-issues" data-testid="gsim-issues">
      {issues.map((i, n) => (
        <li key={n}>
          <Tag tone={i.level === 'error' ? 'error' : 'warn'}>{i.level === 'error' ? t('simulator.error') : t('simulator.warning')}</Tag>
          <span>{i.message}</span>
        </li>
      ))}
    </ul>
  )
}

function FileDetail({ file, t }) {
  return (
    <div data-testid="gsim-file-detail">
      <h4>{t('simulator.fileDetail')}</h4>
      <dl className="gsim-kv">
        <dt>{t('simulator.filename')}</dt><dd>{file.filename}</dd>
        <dt>{t('simulator.uri')}</dt><dd>{file.uri}</dd>
        <dt>{t('simulator.sha256')}</dt><dd>{file.sha256 || '-'}</dd>
        <dt>{t('simulator.probeResult')}</dt><dd>{file.probe}{file.detail ? `: ${file.detail}` : ''}</dd>
      </dl>
      <IssueList issues={file.issues} t={t} />
    </div>
  )
}

function EntryResult({ entry, index, t }) {
  const files = entry.files || []
  const [picked, setPicked] = useState(0)
  const [copied, setCopied] = useState(false)
  const file = files[picked] || files[0]
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(entry.config_yaml || '')
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch { /* clipboard not available: the text stays selectable */ }
  }
  return (
    <section className="gsim-entry" data-testid={`gsim-entry-${index}`}>
      <div className="gsim-entry__head">
        <span className="gsim-entry__name">{entry.name || t('simulator.noName')}</span>
        {entry.backend && <Tag mono title={t('simulator.backend')}>{entry.backend}</Tag>}
        <Tag tone={entry.ok ? 'ok' : 'error'} testId={`gsim-entry-${index}-status`}>{entry.ok ? t('simulator.ok') : t('simulator.notOk')}</Tag>
      </div>

      <h3>{t('simulator.issues')}</h3>
      <IssueList issues={entry.issues} t={t} />

      <h3>{t('simulator.files')}</h3>
      {files.length === 0 ? <p>{t('simulator.noFiles')}</p> : (
        <div className="gsim-files">
          <ul className="gsim-filelist" aria-label={t('simulator.filePicker')}>
            {files.map((f, n) => (
              <li key={`${f.filename}-${n}`}>
                <button type="button" className="gsim-filebtn" aria-pressed={n === picked} onClick={() => setPicked(n)} data-testid={`gsim-file-${index}-${n}`}>
                  <span>{f.filename}</span>
                  <Tag tone={f.issues && f.issues.length ? 'error' : (PROBE_TONE[f.probe] || 'neutral')}>{f.probe}</Tag>
                </button>
              </li>
            ))}
          </ul>
          {file && <FileDetail file={file} t={t} />}
        </div>
      )}

      {entry.config_yaml && (
        <>
          <div className="gsim-bar">
            <h3 className="gsim-bar__grow">{t('simulator.config')}</h3>
            <Button size="sm" variant="ghost" icon="copy" onClick={copy}>{copied ? t('simulator.copied') : t('simulator.copy')}</Button>
          </div>
          <pre className="gsim-yaml" data-testid={`gsim-config-${index}`}>{entry.config_yaml}</pre>
        </>
      )}
    </section>
  )
}

export default function GallerySimulator() {
  const { t } = useTranslation('models')
  const [entry, setEntry] = useState('')
  const [base, setBase] = useState('')
  const [probe, setProbe] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [report, setReport] = useState(null)
  const entryFile = useRef(null)
  const baseFile = useRef(null)

  const readFile = (setter) => async (e) => {
    const f = e.target.files && e.target.files[0]
    e.target.value = ''
    if (f) setter(await f.text())
  }

  const loopback = needsBaseConfig(entry)

  const run = async () => {
    setBusy(true)
    setError('')
    try {
      const body = { entry, probe }
      if (base.trim()) body.base_config = base
      setReport(await modelsApi.simulate(body))
    } catch (err) {
      setReport(null)
      setError(err?.message || String(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Page width="medium" data-testid="gallery-simulator">
      <PageHeader title={t('simulator.title')} supporting={t('simulator.supporting')} />

      <div className="gsim-form">
        <div className="gsim-field">
          <label htmlFor="gsim-entry">{t('simulator.entryLabel')}</label>
          <textarea id="gsim-entry" className="gsim-text" data-testid="gsim-entry-input" spellCheck={false}
            value={entry} onChange={(e) => setEntry(e.target.value)} placeholder={t('simulator.entryPlaceholder')} />
          <div className="gsim-bar">
            <input ref={entryFile} type="file" accept=".yaml,.yml,.json,text/*" className="gsim-file-input" data-testid="gsim-entry-file" onChange={readFile(setEntry)} />
            <Button size="sm" icon="upload" onClick={() => entryFile.current?.click()}>{t('simulator.loadEntryFile')}</Button>
            <Button size="sm" variant="ghost" onClick={() => setEntry(SAMPLE)} data-testid="gsim-sample">{t('simulator.loadSample')}</Button>
          </div>
        </div>

        <div className="gsim-field">
          <label htmlFor="gsim-base">{t('simulator.baseLabel')}</label>
          <textarea id="gsim-base" className="gsim-text gsim-text--base" data-testid="gsim-base-input" spellCheck={false}
            value={base} onChange={(e) => setBase(e.target.value)} placeholder={t('simulator.basePlaceholder')} />
          {loopback && !base.trim() && (
            <p role="status" data-testid="gsim-base-needed">{t('simulator.baseNeeded')}</p>
          )}
          <div className="gsim-bar">
            <input ref={baseFile} type="file" accept=".yaml,.yml,.json,text/*" className="gsim-file-input" data-testid="gsim-base-file" onChange={readFile(setBase)} />
            <Button size="sm" icon="upload" onClick={() => baseFile.current?.click()}>{t('simulator.loadBaseFile')}</Button>
          </div>
        </div>

        <div className="gsim-bar">
          <label className="gsim-bar__grow">
            <input type="checkbox" className="dk-check" checked={probe} onChange={(e) => setProbe(e.target.checked)} data-testid="gsim-probe" /> {t('simulator.probe')}
          </label>
          <Button variant="ghost" onClick={() => { setEntry(''); setBase(''); setReport(null); setError('') }}>{t('simulator.clear')}</Button>
          <Button variant="primary" icon="play" busy={busy} disabled={busy || !entry.trim()} onClick={run} data-testid="gsim-run">
            {busy ? t('simulator.running') : t('simulator.run')}
          </Button>
        </div>
      </div>

      <div className="gsim-results" aria-live="polite">
        {error && <div role="alert" data-testid="gsim-error">{t('simulator.failed', { message: error })}</div>}
        {report && (
          <>
            <div className="gsim-bar">
              <h2 className="gsim-bar__grow">{t('simulator.entries')}</h2>
              <Tag tone={report.ok ? 'ok' : 'error'} testId="gsim-report-status">{report.ok ? t('simulator.reportOk') : t('simulator.reportNotOk')}</Tag>
            </div>
            {(report.errors || []).length > 0 && (
              <ul className="gsim-issues" data-testid="gsim-report-errors">
                {report.errors.map((m, n) => <li key={n}><Tag tone="error">{t('simulator.error')}</Tag><span>{m}</span></li>)}
              </ul>
            )}
            {(report.entries || []).map((e, n) => <EntryResult key={`${e.name}-${n}`} entry={e} index={n} t={t} />)}
          </>
        )}
      </div>
    </Page>
  )
}
