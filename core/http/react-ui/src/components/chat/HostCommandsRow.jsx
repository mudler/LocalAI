/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Callout, Switch } from '../ui'
import { canToggle } from '../../utils/chatHostCommands'
import './hostcommands.css'

// The "Run on this machine" row of the chat's Tools menu, under the Sandbox
// profile. It is for the one chat: an add-on that isolates commands serves
// every other chat. Turning it on is the opposite of isolation, so the row
// says so in words, and says when the person may not turn it on. It is not
// drawn at all when no add-on isolates the commands (see hostCommandsMode).
export default function HostCommandsRow({ view }) {
  const { t } = useTranslation('chats')
  const labelId = useId()
  const noteId = useId()
  const on = Boolean(view.selected)
  const allowed = canToggle(view)
  return (
    <div className="chat-host-commands" data-testid="chat-host-commands">
      <div className="chat-host-commands__head">
        <span id={labelId} className="chat-host-commands__label">{t('hostCommands.label')}</span>
        <Switch checked={on} onChange={view.setEnabled} labelledBy={labelId} describedBy={noteId} disabled={!allowed} testId="chat-host-commands-switch" />
      </div>
      <p id={noteId} className="chat-host-commands__note" data-testid="chat-host-commands-note">
        {on ? t('hostCommands.onNote') : t('hostCommands.offNote')}
      </p>
      {on && (
        <Callout tone="warn" testId="chat-host-commands-warning">
          {t('hostCommands.warning')}{view.consent === 'ask' ? ` ${t('hostCommands.asks')}` : ''}
        </Callout>
      )}
      {on && !view.draft && !view.active && (
        <p className="chat-host-commands__note" role="status" data-testid="chat-host-commands-inactive">{t('hostCommands.inactive')}</p>
      )}
      {!allowed && <p className="chat-host-commands__note" data-testid="chat-host-commands-why">{t('hostCommands.notAllowed')}</p>}
      {view.error && <p className="chat-host-commands__error" role="alert" data-testid="chat-host-commands-error">{t(`hostCommands.${view.error}`)}</p>}
    </div>
  )
}
