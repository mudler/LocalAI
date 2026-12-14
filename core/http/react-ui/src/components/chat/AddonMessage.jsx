import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button } from '../ui'
import { chatsApi } from '../../utils/api'

// A message that an add-on posted into the chat (conversation.post). It is
// marked with the add-on, is not the assistant's and not the person's, and its
// words are shown as plain text: no link, image or markup of an add-on is
// rendered here. A click on one of its actions only records the choice.
export default function AddonMessage({ chatId, msg, onAnswered }) {
  const { t } = useTranslation('chat')
  const [busy, setBusy] = useState(false)
  const [chosen, setChosen] = useState('')
  const [error, setError] = useState('')
  const addon = msg.addon || {}
  const actions = addon.actions || []
  const answered = chosen || addon.answered || ''
  const answer = async (token) => {
    setBusy(true)
    setError('')
    try {
      await chatsApi.answerAddonAction(chatId, token)
      setChosen(token)
      onAnswered?.()
    } catch (e) {
      setError(e.status === 409 ? t('addonMessage.gone') : t('addonMessage.failed'))
      if (e.status === 409) onAnswered?.()
    } finally {
      setBusy(false)
    }
  }
  return (
    <section className="cx-addon-msg" data-testid="addon-message" aria-label={t('addonMessage.from', { name: addon.id })}>
      <p className="cx-addon-msg__from"><Icon name="info" className="cx-hostnote__icon" /> {t('addonMessage.from', { name: addon.id })}</p>
      <p className="cx-addon-msg__text">{msg.text}</p>
      {actions.length > 0 && (answered || addon.open) && (
        <div className="cx-addon-msg__actions">
          {actions.map(a => (
            <Button key={a.token} variant="secondary" size="sm" disabled={busy || Boolean(answered)} aria-pressed={answered === a.token} onClick={() => answer(a.token)} data-testid="addon-action">
              {a.label}
            </Button>
          ))}
        </div>
      )}
      {answered && <p className="cx-addon-msg__note" role="status" data-testid="addon-answered">{t('addonMessage.answered', { label: actions.find(a => a.token === answered)?.label || '' })}</p>}
      {actions.length > 0 && !answered && !addon.open && <p className="cx-addon-msg__note" data-testid="addon-closed">{t('addonMessage.closed')}</p>}
      {error && <p className="cx-addon-msg__note" role="alert">{error}</p>}
    </section>
  )
}
