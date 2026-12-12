/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { chatConnectorsApi } from '../../utils/api'
import { setGrant } from '../../utils/chatAgents'
import { ACT_SEND, sendAllowed, sendChoices, sendRows } from '../../utils/sendList'
import { Button } from '../ui'
import { MaySendSwitch } from './MaySend'
import './send-to.css'

// "Can send to": the destinations of the agent, and whether it may send during
// automations. Picking a destination never turns that permission on.
export default function AgentSendTo({ form, updateField }) {
  const { t } = useTranslation('agents')
  const [data, setData] = useState({ bindings: [], kinds: [], ready: false })
  useEffect(() => {
    let live = true
    Promise.all([chatConnectorsApi.list().catch(() => null), chatConnectorsApi.kinds().catch(() => null)])
      // Without the two reads no row can be judged, so none is called broken.
      .then(([b, k]) => { if (live) setData({ bindings: b?.connectors || [], kinds: k?.kinds || [], ready: !!b && !!k }) })
    return () => { live = false }
  }, [])
  const sendTo = form.send_to || []
  const rows = sendRows(sendTo, data.bindings, data.kinds)
  const choices = sendChoices(sendTo, data.bindings, data.kinds)
  const keyOf = (d) => JSON.stringify([d.connection, d.channel])
  const add = (key) => {
    const c = choices.find((x) => keyOf(x) === key)
    // The one destination that is not chosen yet gives way to a chosen one.
    if (c) updateField('send_to', [...sendTo.filter((d) => d.connection), { connection: c.connection, channel: c.channel }])
  }
  const nameOf = (r) => {
    if (r.state === 'unchosen') return t('sendTo.unchosen')
    return r.name ? t('sendTo.destination', { connection: r.name, channel: r.label }) : t('sendTo.unknown', { channel: r.channel })
  }
  return (
    <div className="aed-conn__block" data-testid="agent-send-to">
      <h4 className="aed-conn__h" id="agent-send-to-h">{t('sendTo.title')}</h4>
      <p className="ag-note">{sendTo.length ? t('sendTo.listed') : t('sendTo.empty')}</p>
      {rows.length > 0 && (
        <ul className="aed-conn__list">
          {rows.map((r) => (
            <li key={keyOf(r)} className="aed-conn__item" data-testid="agent-send-to-row" data-state={data.ready ? r.state : undefined}>
              <span className="aed-conn__name">{nameOf(r)}</span>
              {data.ready && r.state !== 'ok' && <span className="sto-problem" data-testid="agent-send-to-problem">{t(`sendTo.state.${r.state}`)}</span>}
              <Button size="sm" variant="ghost" className="sto-remove" aria-label={t('sendTo.removeFor', { name: nameOf(r) })}
                onClick={() => updateField('send_to', sendTo.filter((d) => keyOf(d) !== keyOf(r)))} data-testid="agent-send-to-remove">
                {t('sendTo.remove')}
              </Button>
            </li>
          ))}
        </ul>
      )}
      {choices.length > 0 ? (
        <span className="dk-select-wrap">
          <select className="dk-select" value="" aria-label={t('sendTo.add')} onChange={(e) => add(e.target.value)} data-testid="agent-send-to-add">
            <option value="" disabled>{t('sendTo.add')}</option>
            {choices.map((c) => <option key={keyOf(c)} value={keyOf(c)}>{t('sendTo.destination', { connection: c.name, channel: c.label })}</option>)}
          </select>
        </span>
      ) : data.ready && <p className="ag-note" data-testid="agent-send-to-none">{t('sendTo.noChoices')}</p>}
      <MaySendSwitch checked={sendAllowed(form)} onChange={(on) => updateField('builtins', setGrant(form.builtins, ACT_SEND, on))} testId="agent-may-send" />
    </div>
  )
}
