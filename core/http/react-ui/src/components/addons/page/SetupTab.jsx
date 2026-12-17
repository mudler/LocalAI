/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { Button, Callout, EmptyState, LoadError, SkeletonRows, Switch, Tag } from '../../ui'
import { MAX_AGENTS } from '../../../addons/delegationCalls'
import { agentName, canAddOther, emptyRoles, keyWords, remindersOnly } from '../../../addons/delegationModel'
import AgentCard from './AgentCard'
import ConnectionsSection from './ConnectionsSection'
import GrantedPlaces from '../../places/GrantedPlaces'
import ResourceNote from './ResourceNote'
import Attention from './SetupNotices'

// "Your setup": what the person lets the add-on use for them. Only what it
// asks for is drawn. Nothing changes until they press Save.
export default function SetupTab({ app, title, setup, items, onTools, onSection, onNavigate, onPanel, places }) {
  const { t, i18n } = useTranslation('addons')
  const { asks, view, draft, busy, status } = setup

  if (status === 'loading') {
    return (
      <div className="ao-setup" data-testid="delegation-loading">
        <SkeletonRows count={2} label={t('setup.loading')} />
        {setup.reading && <p className="ao-note" role="status">{t('setup.reading', { name: setup.reading })}</p>}
      </div>
    )
  }
  if (status === 'error') {
    return (
      <LoadError title={t('setup.loadFailed')} error={setup.loadError} onRetry={setup.retry} testId="delegation-load-error" />
    )
  }

  const agents = view.agents || []
  const rows = draft.agents
  const roles = view.roles || []
  const canAdd = !roles.length && setup.severalAllowed && setup.picks.length === rows.length && rows.length < MAX_AGENTS && agents.length > rows.length
  const kept = (view.delegatedAgents || []).filter(a => !a.agentGone)
  const namesHidden = asks.agent && kept.length > 0 && !view.toolNamesShown
  const staleTools = setup.stale ? Object.entries(setup.stale).filter(([, tools]) => tools.length) : []
  const models = draft.model && !setup.models.includes(draft.model) ? [draft.model, ...setup.models] : setup.models
  const card = (row, i) => <AgentCard key={row.key} app={app} setup={setup} row={row} number={i + 1} onTools={onTools} onNavigate={onNavigate} />
  // With roles the cards follow the roles the add-on declares: one card for an
  // agent that has several, and an empty one for a role nobody has. The agents
  // that hold none come after, in a part of their own.
  const byRole = () => {
    const empty = emptyRoles(roles, rows)
    const seen = new Set()
    const out = []
    for (const role of roles) {
      const row = rows.find(r => r.agent && r.roles.includes(role.id))
      if (!row) out.push(<EmptyRole key={`role-${role.id}`} role={role} required={role.required} setup={setup} />)
      else if (!seen.has(row.key)) { seen.add(row.key); out.push(card(row, out.length)) }
    }
    // An open choice of an other agent has no agent yet; the row that stands
    // in while nothing is chosen is not one.
    const others = rows.filter(r => !r.roles.length && (r.agent || r.extra))
    const canAdd = canAddOther(view, rows)
    return (
      <>
        <div className="ao-agents" data-testid="delegation-roles" data-empty={empty.length}>{out}</div>
        {(others.length > 0 || canAdd) && (
          <div className="ao-others" role="group" aria-labelledby="ao-setup-others" data-testid="delegation-others">
            <h4 id="ao-setup-others" className="ao-others__title">{t('setup.others')}</h4>
            <p className="ao-note">{t('setup.othersNote')}</p>
            {others.length > 0 && <div className="ao-agents">{others.map((r, i) => card(r, out.length + i))}</div>}
            {canAdd && <div><Button size="sm" icon="plus" disabled={busy} onClick={setup.addOther} data-testid="delegation-add-other">{t('setup.addOther')}</Button></div>}
          </div>
        )}
      </>
    )
  }
  const panelButton = (variant) => (
    <Button
      size="sm" variant={variant} icon="sparkles" disabled={busy || setup.dirty} onClick={() => onPanel('')}
      title={setup.dirty ? t('setup.saveFirst') : undefined} data-testid="setup-with-agent"
    >{t('panel.open')}</Button>
  )

  return (
    <div className="ao-setup" data-testid="app-delegation">
      <Attention app={app} setup={setup} items={items} onTools={onTools} onSection={onSection} />
      <p className="ao-note" data-testid="delegation-intro">{t(asks.agent ? (view.inheritTools ? 'delegation.introAgentFollows' : 'delegation.introAgent') : 'delegation.intro')}</p>
      {setup.stale && (
        <Callout
          tone="error" role="alert" testId="delegation-stale"
          actions={staleTools.length > 0 && <Button size="sm" onClick={() => onTools(staleTools[0][0])}>{t('setup.showThem')}</Button>}
        >
          {t('delegation.stale')}
          {staleTools.map(([agent, tools]) => <span key={agent} className="ao-block">{t('setup.changedTools', { name: agentName(view, agent), tools: tools.join(', ') })}</span>)}
        </Callout>
      )}
      <SetupError setup={setup} />
      {remindersOnly(view) && <Callout tone="warn" testId="delegation-reminders-only">{t('delegation.remindersOnly')}</Callout>}

      {asks.agent && (
        <section className="ao-box" aria-labelledby="ao-setup-agents" id="ao-section-agents">
          <header className="ao-box__head">
            <div>
              <h3 id="ao-setup-agents" className="ao-box__title">{t('setup.agents')}</h3>
              <p className="ao-note">{t(asks.run ? 'delegation.agentNote' : 'setup.agentsRead')}</p>
              {roles.length > 0 && <ResourceNote resource={view.resource} plain="setup.rolesDefault" named="setup.rolesDefaultNoun" id="ao-setup-default-agents" testId="delegation-roles-default" />}
              {roles.length > 0 && <p className="ao-note">{t('setup.rolesNote')}</p>}
            </div>
            {agents.length > 0 && panelButton('primary')}
          </header>
          {agents.length === 0
            ? (
              <EmptyState
                title={t('setup.noAgentsTitle')}
                body={t('setup.noAgentsBody', { name: title })}
                actions={<>{panelButton('primary')}<Button size="sm" icon="plus" to="/app/agents/new">{t('setup.newAgent')}</Button></>}
              />
            )
            : roles.length ? byRole() : rows.map(card)}
          {view.delegatedAgents?.some(a => a.agentGone) && <p className="ao-note ao-warn-text" data-testid="delegation-agent-gone">{t('delegation.agentGone')}</p>}
          {setup.tooMany && <Callout tone="warn" testId="delegation-one-agent">{t('delegation.oneAgentOnly')}</Callout>}
          {canAdd && <div><Button size="sm" icon="plus" disabled={busy} onClick={setup.addAgent} data-testid="delegation-add-agent">{t('delegation.addAgent')}</Button></div>}
          {namesHidden && <p className="ao-note" data-testid="delegation-names-hidden">{t('delegation.namesHidden')}</p>}
        </section>
      )}

      {places && (
        <section className="ao-box" id="ao-section-places">
          <GrantedPlaces places={places} addonId={app.id} addonTitle={title} disabled={busy} bindings={view.bindings} onDropChannel={setup.dropChannel} onChanged={(next) => setup.noteDelegation(next.delegation)} />
        </section>
      )}

      {asks.connection && (
        <ConnectionsSection
          places={places}
          setup={setup}
          inbox={(asks.inbox || asks.notifyInbox) && <ul className="ao-rows"><InboxChoice setup={setup} /></ul>}
        />
      )}

      {asks.model && <ModelSection setup={setup} models={models} />}

      {(asks.conversations || (asks.inbox && !asks.connection) || asks.toolCalls) && (
        <section className="ao-box" aria-labelledby="ao-setup-more">
          <h3 id="ao-setup-more" className="ao-box__title">{t(asks.conversations ? 'setup.chats' : 'setup.more')}</h3>
          <ul className="ao-rows">
            {asks.conversations && <Choice checked={draft.conversations} disabled={busy} onChange={(on) => setup.edit({ conversations: on })} label={t('delegation.conversations')} note={t('delegation.conversationsNote')} testId="delegation-conversations" />}
            {asks.inbox && !asks.connection && <InboxChoice setup={setup} />}
            {asks.toolCalls && <Choice checked={draft.toolCalls && setup.picks.length > 0} disabled={busy || setup.picks.length === 0} onChange={(on) => setup.edit({ toolCalls: on })} label={t('delegation.toolCalls')} note={t(setup.picks.some(r => r.toolMode === 'inherit') ? 'delegation.toolCallsNoteFollows' : 'delegation.toolCallsNote')} testId="delegation-tool-calls" widens />}
          </ul>
        </section>
      )}
    </div>
  )
}

// LocalAI notifications. For an add-on that messages connections, they also
// take what no connection can.
function InboxChoice({ setup }) {
  const { t } = useTranslation('addons')
  const fallback = setup.asks.notifyInbox
  return (
    <Choice
      checked={setup.draft.inbox} disabled={setup.busy} onChange={(on) => setup.edit({ inbox: on })}
      label={t(setup.asks.reminderInbox ? 'delegation.remindInbox' : fallback && !setup.asks.inbox ? 'connections.inbox' : 'delegation.inbox')}
      note={setup.asks.reminderInbox ? t('delegation.remindInboxNote') : [setup.asks.inbox ? t('delegation.inboxNote') : '', fallback ? t('connections.inboxNote') : ''].filter(Boolean).join(' ')}
      testId="delegation-inbox"
    />
  )
}

// A role that no agent has: dashed, with the way to give it to one.
function EmptyRole({ role, required, setup }) {
  const { t, i18n } = useTranslation('addons')
  const [choosing, setChoosing] = useState(false)
  const id = useId()
  const title = keyWords(role, 'title', i18n.language)
  const description = keyWords(role, 'description', i18n.language)
  return (
    <div className="ao-agent ao-agent--empty" data-testid="delegation-empty-role" data-role={role.id}>
      <div className="ao-agent__head">
        <div className="ao-agent__who">
          <h4 className="ao-agent__name">{title}<Tag tone={required ? 'warn' : undefined}>{t(required ? 'setup.roleNeeded' : 'setup.roleOptional')}</Tag></h4>
          {description && <span className="ao-note">{description}</span>}
        </div>
        {!choosing && <Button size="sm" icon="plus" disabled={setup.busy} onClick={() => setChoosing(true)} aria-label={t('setup.chooseFor', { role: title })}>{t('setup.chooseAgent')}</Button>}
      </div>
      {choosing && (
        <div className="ao-field">
          <label htmlFor={id}>{t('setup.agentFor', { role: title })}</label>
          <span className="dk-select-wrap">
            <select id={id} className="dk-select" value="" disabled={setup.busy} onChange={(e) => { setChoosing(false); setup.giveRole(role.id, e.target.value) }} data-testid="delegation-role-agent">
              <option value="">{t('delegation.none')}</option>
              {(setup.view.agents || []).map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}
            </select>
          </span>
        </div>
      )}
    </div>
  )
}

export function SetupError({ setup }) {
  const { t } = useTranslation('addons')
  const error = setup.error
  if (!error) return null
  const words = error.kind === 'ownSession' ? t('delegation.ownSession')
    : error.kind === 'undoGone' ? t('setup.undoGone')
    : error.kind === 'elsewhere' ? t('setup.changedElsewhere')
      : error.message || t(error.kind === 'load' ? 'delegation.loadFailed' : 'delegation.saveFailed')
  return <Callout tone={['ownSession', 'undoGone', 'elsewhere'].includes(error.kind) ? 'warn' : 'error'} role="alert" testId="delegation-error">{words}</Callout>
}

function ModelSection({ setup, models }) {
  const { t } = useTranslation('addons')
  const id = useId()
  return (
    <section className="ao-box">
      <div className="ao-field">
        <label htmlFor={id} className="ao-box__title">{t('delegation.model')}</label>
        <p className="ao-note">{t('delegation.modelNote')}</p>
        <span className="dk-select-wrap ao-narrow">
          <select id={id} className="dk-select" value={setup.draft.model} disabled={setup.busy} onChange={(e) => setup.edit({ model: e.target.value })} data-testid="delegation-model">
            <option value="">{t('delegation.none')}</option>
            {models.map(m => <option key={m} value={m}>{m}</option>)}
          </select>
        </span>
      </div>
    </section>
  )
}

// A yes or no that takes effect when the person saves. One that widens what
// the add-on may do says so.
export function Choice({ checked, disabled, onChange, label, note, testId, widens = false }) {
  const { t } = useTranslation('addons')
  const labelId = useId()
  const noteId = useId()
  return (
    <li className="ao-row ao-row--choice">
      <span className="ao-row__name">
        <span id={labelId}>{label}</span>
        {widens && <Tag tone="warn" icon="shield">{t('setup.widens')}</Tag>}
      </span>
      <Switch checked={checked} disabled={disabled} onChange={onChange} labelledBy={labelId} describedBy={noteId} testId={testId} />
      <p className="ao-note ao-choice__note" id={noteId}>{note}</p>
    </li>
  )
}
