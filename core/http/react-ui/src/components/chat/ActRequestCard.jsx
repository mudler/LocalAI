/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Button from '../ui/Button'
import Callout from '../ui/Callout'
import { chatActApi } from '../../utils/api'
import './network.css'

// The card an action waits on when the agent's policy refused it and you watch
// the chat. Allow once covers this call only; For this chat allows the
// permission for the rest of the chat; Always saves it on the agent (shown only
// when you can); Deny refuses. The sentence is written by the server, never by
// the model, and the arguments are shown redacted.
export default function ActRequestCard({ request, chatId, onChange }) {
  const { t } = useTranslation('chats')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const sending = useRef(false)
  if (!request?.id) return null

  // One request at a time; a failure reads the requests again, since the
  // server may have refused it or it was answered from another tab.
  const answer = async (decision) => {
    if (sending.current) return
    sending.current = true
    setBusy(decision)
    setError('')
    try {
      if (decision === 'rerun') await chatActApi.repropose(chatId, request.id)
      else await chatActApi.decide(chatId, request.id, decision)
      onChange?.()
    } catch (e) {
      setError(e.message || 'error')
      setBusy('')
      onChange?.()
    } finally {
      sending.current = false
    }
  }

  // The run that asked started by itself and has ended: nothing waits for a
  // yes, so once and for this chat do nothing. The person makes the permission
  // permanent (or denies it), and then runs it again, once.
  if (request.unattended) {
    const saved = request.state === 'permanent'
    return (
      <Callout
        tone="warn"
        icon="shield"
        className="cmd-consent"
        role="alertdialog"
        title={t('actRequest.endedTitle')}
        testId="chat-act-request"
        actions={saved ? (
          <Button size="sm" variant="primary" disabled={!!busy} onClick={() => answer('rerun')} data-testid="chat-act-request-rerun">{t('actRequest.rerun')}</Button>
        ) : (
          <>
            {request.permanent && <Button size="sm" variant="primary" disabled={!!busy} onClick={() => answer('permanent')} data-testid="chat-act-request-permanent">{t('actRequest.permanent')}</Button>}
            <Button size="sm" variant="ghost" disabled={!!busy} onClick={() => answer('deny')} data-testid="chat-act-request-deny">{t('actRequest.deny')}</Button>
          </>
        )}
      >
        <p data-testid="chat-act-request-text">{request.text}</p>
        {request.summary && <p className="cmd-consent__hint"><code>{request.summary}</code></p>}
        <p className="cmd-consent__hint">{saved ? t('actRequest.rerunHint') : t('actRequest.endedHint')}</p>
        {error && <p className="cmd-consent__error" role="alert">{error}</p>}
      </Callout>
    )
  }

  return (
    <Callout
      tone="warn"
      icon="shield"
      className="cmd-consent"
      role="alertdialog"
      title={t('actRequest.title')}
      testId="chat-act-request"
      actions={(
        <>
          <Button size="sm" variant="primary" disabled={!!busy} onClick={() => answer('once')} data-testid="chat-act-request-once">{t('actRequest.once')}</Button>
          <Button size="sm" disabled={!!busy} onClick={() => answer('run')} data-testid="chat-act-request-run">{t('actRequest.run')}</Button>
          {request.permanent && <Button size="sm" disabled={!!busy} onClick={() => answer('permanent')} data-testid="chat-act-request-permanent">{t('actRequest.permanent')}</Button>}
          <Button size="sm" variant="ghost" disabled={!!busy} onClick={() => answer('deny')} data-testid="chat-act-request-deny">{t('actRequest.deny')}</Button>
        </>
      )}
    >
      <p data-testid="chat-act-request-text">{request.text}</p>
      {request.summary && <p className="cmd-consent__hint"><code>{request.summary}</code></p>}
      {request.permanent && <p className="cmd-consent__hint">{t('actRequest.permanentHint')}</p>}
      {error && <p className="cmd-consent__error" role="alert">{error}</p>}
    </Callout>
  )
}
