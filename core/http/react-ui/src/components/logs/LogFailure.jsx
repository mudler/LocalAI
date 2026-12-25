/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { backendControlApi } from '../../utils/api'
import { modelEditorPath, workerPath } from '../../utils/entityLinks'
import { clockOf } from '../../utils/logLines'
import Icon from '../Icon'
import { Button } from '../ui'

// The problems that the settings of the model can solve.
const SETTINGS_HELP = new Set(['gpuMemory', 'hostMemory', 'outOfMemory', 'architecture', 'missingFile', 'badFile', 'backendMissing', ''])
const BACKEND_HELP = new Set(['sharedLibrary', 'pythonModule', 'architecture', 'backendMissing'])

// Why the last load failed: what the server recorded, the line that says why,
// and what to do next. `line` is null when no process started, or when nothing
// it printed during the load is an error: then the error of the server stands
// alone.
export default function LogFailure({ model, copy, cluster, line, cause, silent, onShowLine, onRetried, addToast }) {
  const { t } = useTranslation('operate')
  const [busy, setBusy] = useState(false)
  const { outcome } = copy
  const retry = async () => {
    setBusy(true)
    try {
      await backendControlApi.load({ model })
      addToast?.(t('logs.failure.retryOk', { model }), 'success')
    } catch (err) {
      addToast?.(t('logs.failure.retryFailed', { model, message: err.message }), 'error')
    } finally {
      setBusy(false)
      onRetried?.()
    }
  }
  const when = clockOf(Date.parse(outcome.ended_at))
  const time = when.day === clockOf(Date.now()).day ? when.time : `${when.day} ${when.time}`
  return (
    <section className="lv-why" aria-label={t('logs.failure.label')} data-testid="log-failure" data-cause={cause || undefined}>
      <Icon name="alert-circle" className="lv-why__icon" />
      <div className="lv-why__body">
        <h3>{copy.nodeId ? t('logs.failure.titleOn', { model, worker: copy.name, time }) : t('logs.failure.title', { model, time })}</h3>
        {cause && <p>{t(`logs.cause.${cause}`)}</p>}
        {line ? (
          <button type="button" className="lv-why__line" title={t('logs.failure.showLine')} onClick={() => onShowLine(line)} data-testid="log-failure-line">{line.text}</button>
        ) : (
          <p className="lv-why__line" data-testid="log-failure-error">{outcome.error}</p>
        )}
        {silent && <p className="lv-why__note">{t('logs.failure.noOutput')}</p>}
        <div className="lv-why__acts">
          <Button size="sm" icon="refresh" busy={busy} onClick={retry}>{t('logs.failure.retry')}</Button>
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
