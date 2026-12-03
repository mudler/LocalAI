/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { automationsApi } from '../../utils/api'
import { parseAutomationFile } from '../../utils/automationFile'
import { setupEvent, setupPayload, setupProblem } from '../../utils/automationDraft'
import { useDescribedStarts } from '../../hooks/useDescribedStarts'
import Dialog from '../Dialog'
import { Button, Callout } from '../ui'
import SetupFields from './SetupFields'

// Imports an automation file. The file holds no connection, so a watched
// event of an add-on asks for its choices here. What arrives is turned off.
export default function ImportDialog({ onClose, onImported }) {
  const { t, i18n } = useTranslation('agents')
  const [text, setText] = useState('')
  const [setup, setSetup] = useState({})
  const [starts, setStarts] = useState([])
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [done, setDone] = useState(null)

  useEffect(() => {
    automationsApi.catalog(i18n.language).then((r) => setStarts(r.starts || [])).catch(() => {})
  }, [i18n.language])

  const parsed = useMemo(() => parseAutomationFile(text), [text])
  const file = parsed.file
  const draft = useMemo(() => ({
    kind: file?.start?.source && file.start.event_type && !file.start.watch ? 'changes' : 'other',
    start: { addon: file?.start?.source || '', types: [file?.start?.event_type || ''], setup: { ...(file?.start?.setup || {}), ...setup } },
  }), [file, setup])
  const { starts: described, describe } = useDescribedStarts(starts, draft, i18n.language)
  const event = setupEvent(draft, described)
  const missing = setupProblem(draft, described, 'ask')

  const read = (input) => { setText(input); setSetup({}); setProblem('') }
  const choose = (e) => { const f = e.target.files?.[0]; if (f) f.text().then(read) }
  const run = async () => {
    setBusy(true)
    setProblem('')
    try {
      const chosen = event ? setupPayload(draft, event) : undefined
      const made = await automationsApi.importFile(file, chosen)
      setDone(made)
    } catch (err) {
      setProblem(err?.body?.problems?.map((p) => p.message).join(' ') || err.message)
    } finally {
      setBusy(false)
    }
  }

  const foot = done ? (
    <>
      <Button variant="ghost" onClick={onClose}>{t('automations.import.close')}</Button>
      <Button variant="primary" onClick={() => onImported(done)} data-testid="au-import-open">{t('automations.import.open')}</Button>
    </>
  ) : (
    <>
      <Button variant="ghost" onClick={onClose}>{t('jobs.edit.discard')}</Button>
      <Button variant="primary" busy={busy} disabled={!file || !!missing} onClick={run} data-testid="au-import-run">{t('automations.import.run')}</Button>
    </>
  )

  return (
    <Dialog title={t('automations.import.title')} onClose={onClose} pending={busy} foot={foot} testId="au-import" closeLabel={t('automations.import.close')}>
      {done ? (
        <div className="aj-form" data-testid="au-import-done">
          <Callout tone="ok">{t('automations.import.done')}</Callout>
          {done.missing_agents?.length > 0 && <Callout tone="warn">{t('automations.import.missingAgents', { names: done.missing_agents.join(', ') })}</Callout>}
          {done.missing_addons?.length > 0 && <Callout tone="warn">{t('automations.import.missingAddons', { names: done.missing_addons.join(', ') })}</Callout>}
          {done.problems?.length > 0 && <p className="dk-hint">{t('automations.import.problems', { count: done.problems.length })}</p>}
          {file?.start?.kind === 'event' && !starts.some((s) => s.addon === file.start.source) && <p className="dk-hint">{t('automations.import.webhook')}</p>}
        </div>
      ) : (
        <div className="aj-form">
          <div className="dk-field">
            <label className="dk-label" htmlFor="au-import-file">{t('automations.import.file')}</label>
            <input id="au-import-file" type="file" accept=".json,application/json" onChange={choose} data-testid="au-import-file" />
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="au-import-text">{t('automations.import.paste')}</label>
            <textarea id="au-import-text" className="dk-textarea dk-input--mono" rows={8} value={text} onChange={(e) => read(e.target.value)} />
            {parsed.error && <p className="dk-field-error" role="alert">{t('automations.import.unreadable')}</p>}
          </div>
          {file && (
            <>
              <p data-testid="au-import-summary">{t('automations.import.summary', { name: file.name, count: file.workflow?.steps?.length || 1 })}</p>
              <p className="dk-hint">{t('automations.import.note')}</p>
              <SetupFields event={event} values={draft.start.setup} describe={describe} onChange={setSetup} />
            </>
          )}
          {problem && <p className="dk-field-error" role="alert" data-testid="au-import-problem">{problem}</p>}
        </div>
      )}
    </Dialog>
  )
}
