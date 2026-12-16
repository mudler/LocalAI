import { useTranslation } from 'react-i18next'

const key = (conn, ch) => JSON.stringify([conn, ch])

// A Send message step: one of the channels the owner approved, and the text.
// Each {name} of the text is a field the step takes.
export default function SendPanel({ step, update, ctx }) {
  const { t } = useTranslation('agents')
  const c = step.config || {}
  const set = (patch) => update({ config: { ...c, ...patch } })
  const conns = (ctx.destinations?.connections || []).filter((x) => x.enabled && x.can_receive_reports && x.talkback_allowed && (x.channels || []).length)
  const current = c.connection ? key(c.connection, c.channel) : ''
  const known = conns.some((x) => x.channels.some((ch) => key(x.id, ch.id) === current))
  return (
    <div className="aj-form">
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-send-${step.id}`}>{t('automations.send.to')}</label>
        <span className="dk-select-wrap">
          <select id={`au-send-${step.id}`} className="dk-select" value={current} data-testid="au-send-to" onChange={(e) => {
            const [connection, channel] = e.target.value ? JSON.parse(e.target.value) : ['', '']
            set({ connection, channel })
          }}>
            <option value="">{t('automations.send.pick')}</option>
            {current && !known && <option value={current}>{t('automations.send.gone', { channel: c.channel })}</option>}
            {conns.map((x) => (
              <optgroup key={x.id} label={[x.name || x.id, x.kind_title].filter(Boolean).join(' · ')}>
                {x.channels.map((ch) => <option key={ch.id} value={key(x.id, ch.id)}>{ch.label || ch.id}</option>)}
              </optgroup>
            ))}
          </select>
        </span>
        <p className="dk-hint">{t(conns.length ? 'automations.send.approved' : 'automations.send.noChannels')}</p>
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-text-${step.id}`}>{t('automations.send.text')}</label>
        <textarea id={`au-text-${step.id}`} className="dk-textarea" rows={4} value={c.text || ''} data-testid="au-send-text"
          placeholder={t('automations.send.textPlaceholder')} onChange={(e) => set({ text: e.target.value })} />
        <p className="dk-hint">{t('automations.agent.placeholderHint')}</p>
      </div>
    </div>
  )
}
