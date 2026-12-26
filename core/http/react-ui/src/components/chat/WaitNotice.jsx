/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Trans, useTranslation } from 'react-i18next'
import { Button } from '../ui'

// The chat is in the line of its agent: the agent already has as many runs
// going as it may. The message is kept and starts by itself when one ends.
// A run that waited too long is given up, with the reason.
//
//   wait    ChatsAgentWait: { agent_name, place, since, going, limit, scope, timed_out, timeout_seconds }
//   onStop  takes the chat out of the line
export default function WaitNotice({ wait, lang, onStop }) {
  const { t } = useTranslation('chat')
  if (wait.timed_out) {
    return (
      <p className="cx-notice cx-notice--error" role="alert" data-testid="chat-wait-lapsed">
        <span>{t('wait.lapsed', { minutes: Math.round((wait.timeout_seconds || 0) / 60) })}</span>
      </p>
    )
  }
  const since = new Date(wait.since).toLocaleTimeString(lang, { hour: '2-digit', minute: '2-digit' })
  const key = wait.scope === 'server' ? 'wait.server' : 'wait.agent'
  return (
    <div className="cx-notice cx-queue" role="status" data-testid="chat-wait" data-place={wait.place}>
      <span>
        <Trans t={t} i18nKey={key} values={{ going: wait.going, limit: wait.limit }} components={{ b: <b /> }} />{' '}
        <span className="cx-queue__place">{t(wait.place > 1 ? 'wait.place' : 'wait.next', { place: wait.place, since })}</span>
      </span>
      <Button variant="ghost" size="sm" onClick={onStop} data-testid="chat-wait-stop">{t('wait.stop')}</Button>
    </div>
  )
}
