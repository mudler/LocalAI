/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// "Send test": the host's fixed line to one place, and what happened. The row
// puts the button beside its title and the result under it.
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import Icon from '../Icon'
import { problemWords } from './words'

export function useTestSend(place, label, onTest) {
  const { t } = useTranslation('addons')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState(null)
  const run = async () => {
    setBusy(true); setResult(null)
    try {
      const r = await onTest(place)
      if (r.ok) setResult({ tone: 'ok', text: t('places.test.sent') })
      else if (r.queued) setResult({ tone: 'wait', text: t('places.test.queued') })
      else setResult({ tone: 'error', text: t('places.test.failed', { reason: problemWords(r, t) }) })
    } catch (e) {
      setResult({ tone: 'error', text: t('places.test.failed', { reason: e.message }) })
    } finally {
      setBusy(false)
    }
  }
  return {
    button: <Button size="sm" variant="ghost" icon="send" busy={busy} onClick={run} aria-label={t('places.test.named', { place: label })} data-testid="place-test">{t('places.test.send')}</Button>,
    result: (
      <span className={`pp-result pp-result--${result?.tone || 'none'}`} role="status" data-testid="place-test-result">
        {result && <><Icon name={result.tone === 'ok' ? 'check-circle' : result.tone === 'wait' ? 'clock' : 'alert-circle'} />{result.text}</>}
      </span>
    ),
  }
}
