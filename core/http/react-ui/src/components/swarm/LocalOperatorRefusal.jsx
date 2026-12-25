/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import CommandBlock from './CommandBlock'
import './addworker.css'

// The server refused a step of Add worker because the request did not come from
// the machine that runs it (authentication is off, so only that machine may
// make a join token or approve a worker). The page says what the server said,
// word for word, and shows the command to run on that machine instead.
//
//   refusal  { message, command } from localOperatorRefusal(); command may be ''
//   onRetry  tries the step again, for a person who now opened the page there
//   className  an extra class, for the space around it on a page of its own
export default function LocalOperatorRefusal({ refusal, onRetry, addToast, className = '', testId = 'local-operator-refusal' }) {
  const { t } = useTranslation('cluster')
  if (!refusal) return null
  return (
    <div className={`aw-refusal ${className}`.trim()} data-testid={testId}>
      <Callout
        tone="warn" role="alert" title={t('add.refused.title')}
        actions={onRetry ? <Button size="sm" icon="refresh" onClick={onRetry} data-testid="refusal-retry">{t('add.token.retry')}</Button> : null}
      >
        <span data-testid="refusal-message">{refusal.message}</span>
      </Callout>
      {refusal.command && (
        <>
          <p className="aw-hint">{t('add.refused.onHost')}</p>
          <CommandBlock command={refusal.command} label={t('add.refused.onHost')} addToast={addToast} />
        </>
      )}
    </div>
  )
}
