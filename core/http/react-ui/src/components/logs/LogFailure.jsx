/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { endingText } from '../../utils/backendRuns'
import { modelEditorPath, workerPath } from '../../utils/entityLinks'
import { reasonText } from '../../utils/loadFailure'
import { clockOf } from '../../utils/logLines'
import { retryLoad } from '../../utils/retryLoad'
import Icon from '../Icon'
import { Button } from '../ui'

// The problems that the settings of the model can solve.
const SETTINGS_HELP = new Set(['gpuMemory', 'hostMemory', 'outOfMemory', 'architecture', 'missingFile', 'badFile', 'backendMissing', ''])
const BACKEND_HELP = new Set(['sharedLibrary', 'pythonModule', 'architecture', 'backendMissing'])

// Why the last load failed: what the server recorded, the line that says why,
// and what to do next. `why` is from explainFailure. Its `line` is null when no process started, or when nothing
// it printed during the load is an error: then the error of the server stands
// alone. With the model loaded on another worker there is no Try again: that
// worker would answer, and the failed one would not be tried. `crash` is the
// record of the process that crashed during the load, or null.
export default function LogFailure({ model, copy, crash, cluster, why, silent, loadedElsewhere, onShowLine, onRetried, addToast }) {
  const { t } = useTranslation('operate')
  const [busy, setBusy] = useState(false)
  const { outcome } = copy
  const { line, cause, message } = why
  const retry = async () => {
    setBusy(true)
    await retryLoad(model, t, addToast)
    setBusy(false)
    onRetried?.()
  }
  const when = clockOf(Date.parse(outcome.ended_at))
  const time = when.day === clockOf(Date.now()).day ? when.time : `${when.day} ${when.time}`
  return (
    <section className="lv-why" aria-label={t('logs.failure.label')} data-testid="log-failure" data-cause={cause || undefined}>
      <Icon name="alert-circle" className="lv-why__icon" />
      <div className="lv-why__body">
        <h3>{copy.nodeId ? t('logs.failure.titleOn', { model, worker: copy.name, time }) : t('logs.failure.title', { model, time })}</h3>
        <p data-testid="log-failure-reason">{reasonText(t, why)}</p>
        {line ? (
          <button type="button" className="lv-why__line" title={t('logs.failure.showLine')} onClick={() => onShowLine(line)} data-testid="log-failure-line">{line.short}</button>
        ) : cause && message && (
          <p className="lv-why__line" data-testid="log-failure-error">{message}</p>
        )}
        {crash && <p className="lv-why__note" data-testid="log-failure-process">{t('logs.failure.process', { ending: endingText(t, crash) })}</p>}
        {silent && <p className="lv-why__note">{t('logs.failure.noOutput')}</p>}
        <div className="lv-why__acts">
          {!loadedElsewhere && <Button size="sm" icon="refresh" busy={busy} onClick={retry}>{t('logs.failure.retry')}</Button>}
          {SETTINGS_HELP.has(cause) && <Button size="sm" variant="ghost" to={modelEditorPath(model)}>{t('logs.failure.settings')}</Button>}
          {BACKEND_HELP.has(cause) && <Button size="sm" variant="ghost" to="/app/backends">{t('logs.failure.backends')}</Button>}
          {copy.nodeId
            ? <Button size="sm" variant="ghost" to={workerPath(copy.nodeId)}>{t('logs.failure.worker')}</Button>
            : (cause === 'gpuMemory' || cause === 'hostMemory' || cause === 'disk') && !cluster && <Button size="sm" variant="ghost" to="/app/nodes">{t('logs.failure.machine')}</Button>}
        </div>
      </div>
    </section>
  )
}
