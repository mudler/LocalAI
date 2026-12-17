/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { Button, Callout } from '../../ui'
import { agentName } from '../../../addons/delegationModel'
import { NEW_CONNECTION } from './ConnectionsSection'
import NotifyChoice from './NotifyChoice'
import { bindingOf, destinationWarning, list, titleOf, toolTitle } from './words'

// What needs the person, one thing to do for each. One entry is a callout; more
// are a list under one.
export default function Attention({ app, setup, items, onTools, onSection }) {
  const { t, i18n } = useTranslation('addons')
  if (!items.length) return null
  // Nothing to warn of for an add-on that sends no message.
  const warningFor = (binding) => (setup.view.asks?.includes('connector.notify')
    ? (chat) => destinationWarning(setup.view, chat, binding, t, i18n.language)
    : undefined)
  const rows = items.map((item) => {
    const name = item.agent ? agentName(setup.view, item.agent) : item.name || ''
    const read = setup.choices[item.agent]
    const tools = item.tools ? list(item.tools.map(n => toolTitle(read, n, app)), i18n.language) : ''
    const role = item.role ? titleOf(setup.view.roles, item.role, i18n.language) : ''
    const action = item.kind === 'toolsChanged' ? { label: t('setup.needs.reviewTools', { count: item.tools.length }), onClick: () => onTools(item.agent) }
      : item.kind === 'reconfirm' ? { label: t('card.review'), onClick: () => onTools(item.agent) }
        : item.kind === 'noGrant' || item.kind === 'unreadable' ? { label: t('setup.openAgent'), to: `/app/agents/${encodeURIComponent(item.agent)}/edit` }
          : item.kind === 'bindingOff' ? { label: t('setup.connection.open'), to: NEW_CONNECTION }
            : { label: t('card.review'), onClick: () => onSection(item.kind === 'channelPaused' ? 'places' : item.kind.startsWith('binding') || item.kind === 'channelGone' ? 'connections' : 'agents') }
    return {
      key: `${item.kind}:${item.agent || item.role || item.id || ''}`,
      kind: item.kind,
      title: t(`setup.needs.${item.kind}.title`, { name, role, count: item.tools?.length || 0 }),
      text: t(`setup.needs.${item.kind}.text`, { name, role, tools }),
      action: item.kind === 'bindingNoChat' && bindingOf(setup.view, item.id)
        ? <NotifyChoice binding={bindingOf(setup.view, item.id)} disabled={setup.busy || setup.dirty} onDone={setup.retry} warning={warningFor(bindingOf(setup.view, item.id))} />
        : <Button size="sm" to={action.to} onClick={action.onClick}>{action.label}</Button>,
    }
  })
  if (rows.length === 1) {
    return (
      <Callout tone="warn" className="ao-attention" title={rows[0].title} actions={rows[0].action} testId="setup-attention" data-kind={rows[0].kind}>
        {rows[0].text}
      </Callout>
    )
  }
  return (
    <section className="ao-needs" aria-label={t('setup.needs.title', { count: rows.length })} data-testid="setup-attention">
      <Callout tone="warn" title={t('setup.needs.title', { count: rows.length })} />
      <ul className="ao-box ao-needs__list">
        {rows.map(r => (
          <li key={r.key} className="ao-needs__row" data-kind={r.kind}>
            <Icon name="warning" aria-hidden="true" />
            <span className="ao-needs__text"><strong>{r.title}</strong><span>{r.text}</span></span>
            {r.action}
          </li>
        ))}
      </ul>
    </section>
  )
}
