/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { chatAgentsApi } from '../../utils/api'
import { ACT_SEND, allowSendBody, sendState } from '../../utils/sendList'
import { actsAfter } from '../../utils/triggerActs'
import { Button, Callout, Switch } from '../ui'
import './send-to.css'

// The switch "May send during automations". It drives what already decides
// it: the grant act.send of an agent, or the act act.send of an automation.
export function MaySendSwitch({ checked, onChange, disabled = false, testId }) {
  const { t } = useTranslation('agents')
  const id = useId()
  return (
    <div className="sto-may">
      <div className="sto-may__row">
        <Switch checked={checked} onChange={onChange} disabled={disabled} labelledBy={`${id}-l`} describedBy={`${id}-h`} testId={testId} />
        <span className="sto-may__label" id={`${id}-l`}>{t('sendTo.may')}</span>
      </div>
      <p className="dk-hint" id={`${id}-h`}>{t('sendTo.mayHelp')}</p>
    </div>
  )
}

// The switch of an automation. When its agent does not hold the grant, it says
// so and offers to give it. agent is the saved agent, or null with none.
// readOnly is a trigger that reads only, whatever it lists.
export function AutomationSend({ acts, onActs, agent, onAllowed, readOnly = false }) {
  const { t } = useTranslation('agents')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const { on, allowed } = sendState(acts, agent)
  const own = !agent?.access || agent.access.role === 'owner'
  const allow = async () => {
    setBusy(true)
    setError('')
    try {
      await chatAgentsApi.update(agent.id, allowSendBody(agent))
      await onAllowed?.()
    } catch (e) {
      setError(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div data-testid="au-may-send">
      <MaySendSwitch checked={on} disabled={readOnly || (!allowed && !on)} onChange={(v) => onActs(actsAfter(acts, ACT_SEND, v))} testId="au-may-send-switch" />
      {!allowed && !readOnly && (
        <Callout tone="warn" testId="au-may-send-blocked" title={t('sendTo.blockedTitle', { agent: agent.name })}
          actions={own && <Button size="sm" disabled={busy} onClick={allow} data-testid="au-may-send-allow">{t('sendTo.allowAgent')}</Button>}>
          {own ? t('sendTo.blocked') : t('sendTo.blockedShared')}
          {error && <p role="alert">{t('sendTo.allowFailed', { message: error })}</p>}
        </Callout>
      )}
    </div>
  )
}
