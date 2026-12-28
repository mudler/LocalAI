/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { endingOf } from '../../utils/backendRuns'
import { workerPath } from '../../utils/entityLinks'
import { clockOf } from '../../utils/logLines'
import { retryLoad } from '../../utils/retryLoad'
import Icon from '../Icon'
import { Button } from '../ui'

// The sentence of a crash. The Overview uses it too.
export function crashText(t, run) {
  const { key, values } = endingOf(run)
  return t(`logs.crash.${key}`, values)
}

// The process of a loaded model crashed and nothing runs in its place: how the
// process ended, the last error that it printed, and what to do next. The error
// is not named as the cause, because nothing says that it is.
export default function LogCrash({ model, copy, run, line, runsElsewhere, onShowLine, onRetried, addToast }) {
  const { t } = useTranslation('operate')
  const [busy, setBusy] = useState(false)
  const retry = async () => {
    setBusy(true)
    await retryLoad(model, t, addToast)
    setBusy(false)
    onRetried?.()
  }
  const when = clockOf(Date.parse(run.ended_at))
  const time = when.day === clockOf(Date.now()).day ? when.time : `${when.day} ${when.time}`
  return (
    <section className="lv-why" aria-label={t('logs.crash.label')} data-testid="log-crash">
      <Icon name="alert-circle" className="lv-why__icon" />
      <div className="lv-why__body">
        <h3>{copy.nodeId ? t('logs.crash.titleOn', { model, worker: copy.name, time }) : t('logs.crash.title', { model, time })}</h3>
        <p data-testid="log-crash-ending">{crashText(t, run)}</p>
        {line && (
          <>
            <p>{t('logs.crash.lastError')}</p>
            <button type="button" className="lv-why__line" title={t('logs.failure.showLine')} onClick={() => onShowLine(line)}>{line.short}</button>
          </>
        )}
        <div className="lv-why__acts">
          {!runsElsewhere && !copy.offline && <Button size="sm" icon="refresh" busy={busy} onClick={retry}>{t('logs.crash.load')}</Button>}
          {copy.nodeId && <Button size="sm" variant="ghost" to={workerPath(copy.nodeId)}>{t('logs.failure.worker')}</Button>}
        </div>
      </div>
    </section>
  )
}
