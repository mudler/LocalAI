/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { Button, Callout, SkeletonRows, Tag } from '../../ui'
import { apiUrl } from '../../../utils/basePath'
import { MAX_CONNECTIONS, bindingNote } from '../../../addons/delegationCalls'
import { agentName, bindingName, destinationFields, hasDestinations, keyWords, missingDefaults, missingAddonGrant, toolFacts, runTools } from '../../../addons/delegationModel'
import { grantsOf } from '../../../addons/setupFlow'
import { monogram } from '../addonState'
import ToolPicker from '../page/ToolPicker'
import { Choice } from '../page/SetupTab'
import DestinationFields from '../page/DestinationFields'
import GrantedPlaces from '../../places/GrantedPlaces'
import { grantLabels } from '../../places/placesModel'
import { placeWords } from '../../places/words'
import { NEW_CONNECTION } from '../page/ConnectionsSection'
import { changeWords, routeWords, grantTitle, list, titleOf } from '../page/words'

const editor = (agent) => apiUrl(`/app/agents/${encodeURIComponent(agent)}/edit`)

// A link that keeps the panel: what it opens is in another tab.
function Aside({ href, children, icon = 'external-link' }) {
  return <Button size="sm" variant="ghost" icon={icon} href={href} target="_blank" rel="noreferrer">{children}</Button>
}

const grantKey = (grant) => grant.replace(/^act\./, '')

export function AgentStep({ panel, title }) {
  const { t, i18n } = useTranslation('addons')
  const { view, agents, agent, data, role, asks } = panel
  const roles = view.roles || []
  const id = useId()
  const current = roles.find(r => r.id === role)
  const sharedChip = (a) => a.access?.owner
  return (
    <>
      {roles.length > 0 && (
        <div className="ao-field">
          <label htmlFor={id}>{t('panel.role')}</label>
          <span className="dk-select-wrap ao-narrow">
            <select id={id} className="dk-select" value={role} disabled={panel.busy} onChange={(e) => panel.chooseRole(e.target.value)} data-testid="panel-role">
              {roles.map(r => <option key={r.id} value={r.id}>{t(r.required ? 'panel.roleNeeded' : 'panel.roleOptional', { role: keyWords(r, 'title', i18n.language) })}</option>)}
            </select>
          </span>
          {current?.description && <p className="ao-note">{keyWords(current, 'description', i18n.language)}</p>}
        </div>
      )}
      <fieldset className="ao-panel__agents">
        <legend>{t('panel.which')}</legend>
        {agents.length === 0 && <p className="ao-note">{t('panel.noAgents')}</p>}
        {agents.map(a => (
          <label key={a.id} className="ao-pick" data-selected={agent === a.id || undefined} data-testid="panel-agent" data-agent={a.id}>
            <input type="radio" className="dk-radio" name="panel-agent" value={a.id} checked={agent === a.id} disabled={panel.busy} onChange={() => panel.choose(a.id)} />
            <span className="ao-avatar" aria-hidden="true">{monogram(a.name || a.id)}</span>
            <span className="ao-pick__text">
              <span className="ao-row__name">{a.name || a.id}</span>
              {a.uses && <span className="ao-note">{[usesWords(a.uses, t), data.own[a.id]?.model].filter(Boolean).join(' · ')}</span>}
              {a.has && (
                <span className="ao-agent__chips">
                  <Has on={a.has.addon} yes={t('setup.hasAddon')} no={t('panel.lacksAddon')} />
                  {data.setup?.suggestion?.skills?.length > 0 && <Has on={a.has.skills.length === data.setup.suggestion.skills.length} yes={t('panel.hasSkill')} no={t('panel.lacksSkill')} />}
                  {asks.run && <Has on={a.has.acts.includes('act.addons')} yes={t('setup.mayAct')} no={t('setup.mayNotAct')} />}
                </span>
              )}
            </span>
          </label>
        ))}
        {data.shared.map(a => (
          <div key={a.id} className="ao-pick" data-disabled="true" data-testid="panel-shared-agent">
            <Icon name="lock" aria-hidden="true" />
            <span className="ao-avatar" aria-hidden="true">{monogram(a.name || a.id)}</span>
            <span className="ao-pick__text">
              <span className="ao-row__name">{a.name || a.id}</span>
              <span className="ao-note">{sharedChip(a) ? t('panel.sharedBy', { owner: a.access.owner }) : t('panel.shared')}</span>
            </span>
          </div>
        ))}
        <NewAgent panel={panel} title={title} />
      </fieldset>
    </>
  )
}

const usesWords = (uses, t) => [
  uses.chats ? t(uses.chatsMore ? 'panel.usedChatsMore' : 'panel.usedChats', { count: uses.chats }) : '',
  uses.automations ? t('panel.usedAutomations', { count: uses.automations }) : '',
].filter(Boolean).join(', ') || t('panel.unused')

function Has({ on, yes, no }) {
  return on ? <Tag tone="ok" icon="check">{yes}</Tag> : <Tag icon="circle">{no}</Tag>
}

function NewAgent({ panel, title }) {
  const { t } = useTranslation('addons')
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [model, setModel] = useState('')
  const nameId = useId()
  const modelId = useId()
  if (!open) {
    return (
      <div className="ao-pick ao-pick--new">
        <Button variant="ghost" icon="plus" disabled={panel.busy} onClick={() => { setName(t('panel.newName', { name: title })); setModel(panel.models[0] || ''); setOpen(true) }} data-testid="panel-new-agent">{t('panel.newAgent')}</Button>
        <span className="ao-note">{t('panel.newAgentNote')}</span>
      </div>
    )
  }
  const chosen = model || panel.models[0] || ''
  return (
    <div className="ao-pick ao-pick--form" data-testid="panel-new-agent-form">
      <div className="ao-field">
        <label htmlFor={nameId}>{t('panel.agentName')}</label>
        <input id={nameId} className="dk-input" value={name} maxLength={80} disabled={panel.busy} onChange={(e) => setName(e.target.value)} />
      </div>
      <div className="ao-field">
        <label htmlFor={modelId}>{t('panel.agentModel')}</label>
        <span className="dk-select-wrap">
          <select id={modelId} className="dk-select" value={chosen} disabled={panel.busy} onChange={(e) => setModel(e.target.value)}>
            {panel.models.map(m => <option key={m} value={m}>{m}</option>)}
          </select>
        </span>
      </div>
      <p className="ao-note">{t('panel.createNote')}</p>
      <div className="ao-panel__row">
        <Button size="sm" variant="ghost" disabled={panel.busy} onClick={() => setOpen(false)}>{t('catalog.cancel')}</Button>
        <Button size="sm" variant="secondary" busy={panel.busy} disabled={panel.busy || !name.trim() || !chosen} onClick={async () => { if (await panel.create(name.trim(), chosen)) setOpen(false) }} data-testid="panel-create-agent">{t('panel.create')}</Button>
      </div>
    </div>
  )
}

// One change with its own tick. One the agent already has is only said.
function Change({ has, checked, onChange, title, children, tag, testId, disabled }) {
  const { t } = useTranslation('addons')
  const id = useId()
  return (
    <li className="ao-change" data-testid={testId}>
      {has
        ? <Icon name="check" aria-hidden="true" />
        : <input type="checkbox" className="dk-check" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} aria-labelledby={id} />}
      <div className="ao-change__text">
        <span className="ao-row__name"><span id={id}>{title}</span>{has ? <Tag tone="ok">{t('panel.alreadyHas')}</Tag> : tag}</span>
        {children}
      </div>
    </li>
  )
}

export function ChangesStep({ panel, title }) {
  const { t } = useTranslation('addons')
  const { options, ticks, state, data, text } = panel
  const [editing, setEditing] = useState(false)
  const textId = useId()
  if (!options) return <p className="ao-note">{t('panel.chooseFirst')}</p>
  const instructions = data.own[panel.agent]?.instructions?.trim() || ''
  const widening = options.acts.filter(a => !a.has)
  const widens = <Tag tone="warn" icon="shield">{t('setup.widens')}</Tag>
  const toggle = (key, value, on) => panel.setTicks({ [key]: on ? [...ticks[key], value] : ticks[key].filter(x => x !== value) })
  return (
    <>
      <p>{t('panel.changesIntro', { name: state.name, uses: usesWords(state.uses, t) })}</p>
      {state.project && <p className="ao-note">{t('panel.projectAgent')}</p>}
      <ul className="ao-changes">
        <Change testId="panel-change-addon" has={options.addon.has} checked={ticks.addon} disabled={panel.busy} onChange={(on) => panel.setTicks({ addon: on })}
          title={t('panel.addAddon', { name: title })} tag={<><Tag>{t('panel.needed')}</Tag>{options.addon.widens && widens}</>}>
          <span className="ao-note">{t('panel.addAddonNote')}</span>
          {options.addon.widens && <span className="ao-note ao-change__reason" data-testid="panel-addon-widens">{t('panel.addAddonWidens', { name: state.name })}</span>}
        </Change>
        {options.skills.map(s => (
          <Change key={s.name} testId={`panel-change-skill-${s.name}`} has={s.has} checked={ticks.skills.includes(s.name)} disabled={panel.busy} onChange={(on) => toggle('skills', s.name, on)} title={t('panel.addSkill', { skill: s.name })}>
            <span className="ao-note">{t('panel.addSkillNote')}</span>
          </Change>
        ))}
        {options.instructions && (
          <Change testId="panel-change-instructions" has={options.instructions.has} checked={ticks.instructions} disabled={panel.busy} onChange={(on) => panel.setTicks({ instructions: on })} title={t('panel.addInstructions')}>
            {!options.instructions.has && (
              <>
                <span className="ao-note">{t(text === options.instructions.text ? 'panel.suggested' : 'panel.suggestedEdited')}</span>
                <div className="ao-diff">
                  {instructions && <p className="ao-diff__old">{instructions.length > 120 ? `…${instructions.slice(-120)}` : instructions}</p>}
                  {editing
                    ? <textarea id={textId} className="dk-textarea ao-diff__edit" rows={6} maxLength={options.instructions.max} value={text} disabled={panel.busy} aria-label={t('panel.editText')} onChange={(e) => panel.setText(e.target.value)} data-testid="panel-instructions-edit" />
                    : <p className="ao-diff__new" data-testid="panel-instructions-text">{text}</p>}
                </div>
                <span className="ao-panel__row">
                  <Button size="sm" variant="ghost" icon={editing ? 'check' : 'pencil'} disabled={panel.busy} aria-expanded={editing} onClick={() => setEditing(v => !v)} data-testid="panel-instructions-toggle">{t(editing ? 'panel.doneEditing' : 'panel.editText')}</Button>
                  <span className="ao-note">{t('panel.addedAtEnd')}</span>
                </span>
              </>
            )}
          </Change>
        )}
        {options.acts.map(a => (
          <Change key={a.grant} testId={`panel-change-grant-${a.grant}`} has={a.has} checked={ticks.acts.includes(a.grant)} disabled={panel.busy} onChange={(on) => toggle('acts', a.grant, on)} title={grantTitle(t, a.grant)} tag={widens}>
            <span className="ao-note">{t(`panel.act.${grantKey(a.grant)}.text`)}</span>
            {a.reason && <span className="ao-note ao-change__reason">{t('panel.addonSays', { reason: a.reason })}</span>}
          </Change>
        ))}
      </ul>
      {widening.length > 0 && (
        <Callout tone="warn" testId="panel-widens">{t('panel.widensNote', { count: widening.length, name: state.name })}</Callout>
      )}
      <p className="ao-note">{t('panel.suggestionNote')}</p>
    </>
  )
}

export function ToolsStep({ panel, app, title }) {
  const { t } = useTranslation('addons')
  const { tools, agent, view, data } = panel
  if (!agent) return <p className="ao-note">{t('panel.chooseFirst')}</p>
  if (!tools || (!tools.read && !tools.error)) return <SkeletonRows count={3} label={t('setup.reading', { name: panel.state?.name || agent })} />
  if (tools.error || tools.read.unavailable) {
    return (
      <Callout tone="error" role="alert" actions={<Button size="sm" onClick={panel.retryTools}>{t('panel.retry')}</Button>} testId="panel-tools-error">
        {tools.error || t('delegation.agentUnreadable')}
      </Callout>
    )
  }
  const others = panel.planned
    ? panel.planned.draft.agents.filter(r => r.agent !== agent && data.choices[r.agent] && !data.choices[r.agent].unavailable && r.agentTools.length)
      .map(r => ({ id: r.agent, name: agentName(view, r.agent), tools: data.choices[r.agent].tools, ticked: r.agentTools }))
    : []
  return (
    <>
      <p className="ao-note">{t(tools.toolMode === 'inherit' ? 'delegation.agentToolsNoteFollows' : 'delegation.agentToolsNote')}</p>
      <div className="ao-picker" aria-busy={tools.loading || undefined}>
        <ToolPicker app={app} title={title} agent={agent} read={tools.read} row={panel.toolRow} offer={Boolean(view.inheritTools)} listed={panel.stored?.agentTools || []} busy={panel.busy || tools.loading} changed={new Set(tools.changed)} others={others} newTab onChange={panel.setTools} />
      </div>
    </>
  )
}

export function ReachStep({ panel, title, places }) {
  const { t, i18n } = useTranslation('addons')
  const { view, reach, asks } = panel
  const bindings = view.bindings || []
  const purposes = view.purposes || []
  const several = purposes.length > 0
  const chosen = reach.connections
  const of = (id) => chosen.find(c => c.binding === id)
  const update = (id, patch) => panel.setReach({ connections: chosen.map(c => c.binding === id ? { ...c, ...patch } : c) })
  const set = (id, on, forPurposes = []) => {
    if (!on) panel.setReach({ connections: chosen.filter(c => c.binding !== id) })
    else if (!several) panel.setReach({ connections: [{ binding: id, purposes: [] }] })
    // Touching a purpose ends "every purpose": what is ticked is what it takes.
    else if (of(id)) update(id, { purposes: forPurposes, every: false })
    else panel.setReach({ connections: [...chosen, { binding: id, purposes: forPurposes, ...destinationFields(view) }] })
  }
  const models = reach.model && !panel.models.includes(reach.model) ? [reach.model, ...panel.models] : panel.models
  const gone = chosen.filter(c => !bindings.some(b => b.id === c.binding))
  return (
    <>
      {places && (
        <GrantedPlaces places={places} addonId={panel.addonId} addonTitle={title} disabled={panel.busy}
          bindings={view.bindings} onDropChannel={panel.dropChannel} onChanged={(next) => panel.noteDelegation(next.delegation)} />
      )}
      {asks.connection && (
        <section aria-label={t('panel.reachTitle')}>
          <h3 className="ao-box__title">{t(places ? 'places.defaults.title' : 'panel.reachTitle')}</h3>
          <p className="ao-note">{t(places ? 'places.defaults.note' : asks.reminderConnection ? 'connections.noteReminders' : several ? 'connections.note' : 'connections.noteOne')}</p>
          {bindings.length === 0 && <p className="ao-note">{t(asks.reminderConnection ? 'setup.connection.noneBodyReminders' : 'setup.connection.noneBody')}</p>}
          <ul className="ao-changes">
            {gone.map(c => (
              <li key={c.binding} className="ao-change">
                <input type="checkbox" className="dk-check" checked onChange={() => set(c.binding, false)} aria-label={t('setup.connection.gone')} />
                <span className="ao-change__text"><span className="ao-row__name">{t('setup.connection.gone')}</span></span>
              </li>
            ))}
            {bindings.map(b => {
              const c = of(b.id)
              const note = bindingNote(b)
              const full = !c && several && chosen.length >= MAX_CONNECTIONS
              return (
                <li key={b.id} className="ao-change" data-testid="panel-connection" data-binding={b.id}>
                  <input type="checkbox" className="dk-check" checked={Boolean(c)} disabled={panel.busy || full || (b.unavailable && !c)} onChange={(e) => set(b.id, e.target.checked)} aria-label={bindingName(b)} />
                  <div className="ao-change__text">
                    <span className="ao-row__name">{bindingName(b)}</span>
                    <span className="ao-note">{b.buttons ? t('connections.buttons', { kind: b.kind }) : b.kind}</span>
                    {several && (
                      <span className="ao-panel__purposes">
                        {purposes.map(p => {
                          const on = Boolean(c) && (c.every || c.purposes.includes(p.id))
                          const rest = (c?.every ? purposes.map(x => x.id) : c?.purposes || []).filter(x => x !== p.id)
                          return (
                            <label key={p.id} className="dk-choice ao-choice">
                              <input type="checkbox" className="dk-check" checked={on} disabled={panel.busy || full || b.unavailable}
                                onChange={(e) => set(b.id, true, e.target.checked ? [...rest, p.id] : rest)} data-testid={`panel-purpose-${b.id}-${p.id}`} />
                              <span title={keyWords(p, 'description', i18n.language)}>{keyWords(p, 'title', i18n.language)}</span>
                            </label>
                          )
                        })}
                      </span>
                    )}
                    {several && c && !c.every && !c.purposes.length && <span className="ao-note ao-warn-text">{t('panel.choosePurpose')}</span>}
                    {hasDestinations(view) && c && !b.unavailable && (
                      <DestinationFields binding={b} grant={c} places={places} disabled={panel.busy} onChange={patch => update(b.id, patch)} />
                    )}
                    {note && !(hasDestinations(view) && note === 'noChat') && <span className="ao-note ao-warn-text">{t(`delegation.note.${note}`)}</span>}
                  </div>
                </li>
              )
            })}
          </ul>
          <div className="ao-panel__row">
            <Aside href={apiUrl(NEW_CONNECTION)} icon="plus">{t('setup.connection.new')}</Aside>
            <Button size="sm" variant="ghost" icon="refresh" disabled={panel.busy} onClick={panel.reloadConnections} data-testid="panel-connections-reload">{t('panel.checkAgain')}</Button>
          </div>
        </section>
      )}
      {asks.model && (
        <div className="ao-field">
          <label htmlFor="panel-model">{t('delegation.model')}</label>
          <span className="dk-select-wrap ao-narrow">
            <select id="panel-model" className="dk-select" value={reach.model} disabled={panel.busy} onChange={(e) => panel.setReach({ model: e.target.value })} data-testid="panel-model">
              <option value="">{t('delegation.none')}</option>
              {models.map(m => <option key={m} value={m}>{m}</option>)}
            </select>
          </span>
          <p className="ao-note">{t('delegation.modelNote')}</p>
        </div>
      )}
      <ul className="ao-rows">
        {(asks.inbox || asks.notifyInbox) && (
          <Choice checked={reach.inbox} disabled={panel.busy} onChange={(on) => panel.setReach({ inbox: on })}
            label={t(asks.reminderInbox ? 'delegation.remindInbox' : asks.notifyInbox && !asks.inbox ? 'connections.inbox' : 'delegation.inbox')}
            note={asks.reminderInbox ? t('delegation.remindInboxNote') : [asks.inbox ? t('delegation.inboxNote') : '', asks.notifyInbox ? t('connections.inboxNote') : ''].filter(Boolean).join(' ')}
            testId="panel-inbox" />
        )}
        {asks.conversations && <Choice checked={reach.conversations} disabled={panel.busy} onChange={(on) => panel.setReach({ conversations: on })} label={t('delegation.conversations')} note={t('delegation.conversationsNote')} testId="panel-conversations" />}
        {asks.toolCalls && <Choice checked={reach.toolCalls} disabled={panel.busy} onChange={(on) => panel.setReach({ toolCalls: on })} label={t('delegation.toolCalls')} note={t(panel.toolRow?.toolMode === 'inherit' ? 'delegation.toolCallsNoteFollows' : 'delegation.toolCallsNote')} testId="panel-tool-calls" widens />}
      </ul>
    </>
  )
}

// A change to the agent, as a line of the review.
export function agentChangeWords(change, t, title) {
  switch (change.op) {
    case 'addAddon': return t('panel.addAddon', { name: title })
    case 'addSkill': return t('panel.addSkill', { skill: change.value })
    case 'appendInstructions': return t('panel.addText', { count: change.value.length })
    case 'grant': return grantTitle(t, change.value)
    default: return change.op
  }
}

function Block({ label, onChange, children, testId }) {
  const { t } = useTranslation('addons')
  return (
    <section className="ao-review" data-testid={testId}>
      <header className="ao-box__head">
        <h3 className="ao-review__title">{label}</h3>
        {onChange && <Button size="sm" variant="ghost" onClick={onChange} aria-label={t('panel.changeNamed', { name: label })}>{t('setup.changeAgent')}</Button>}
      </header>
      <ul className="ao-review__lines">{children}</ul>
    </section>
  )
}

const Line = ({ icon, children }) => <li><Icon name={icon} aria-hidden="true" /><span>{children}</span></li>

export function ReviewStep({ panel, app, title, places }) {
  const { t, i18n } = useTranslation('addons')
  const { view, asks, reach, planned, tools, changes, options, state, role, steps, data } = panel
  const language = i18n.language
  if (asks.agent && !panel.agent) return <p className="ao-note">{t('panel.chooseFirst')}</p>
  if (!planned) return <ToolsStep panel={panel} app={app} title={title} />
  const name = state?.name || agentName(view, panel.agent)
  const held = tools?.read?.acts || []
  const on = asks.agent ? runTools(tools.read, panel.toolRow) : []
  const facts = asks.agent ? tools.read.tools.filter(x => on.includes(x.name)).map(x => toolFacts(x, { addonId: app.id, addonTitle: title })) : []
  const writes = facts.filter(f => f.writes)
  const own = facts.filter(f => f.private)
  const refused = (options?.acts || []).filter(a => !a.has && !grantsOf(changes).includes(a.grant))
  const stops = asks.run && asks.agent && missingAddonGrant(on, tools.read.tools, held)
  const mayAllow = refused.some(a => a.grant === 'act.addons')
  const purposes = view.purposes || []
  const uncovered = hasDestinations(view) ? missingDefaults(view, reach.connections) : purposes.filter(p => !reach.connections.some(c => c.every || c.purposes.includes(p.id)))
  const lost = purposes.length ? uncovered.map(p => keyWords(p, 'title', language)) : []
  const go = (id) => (steps.includes(id) ? () => panel.setStep(id) : undefined)
  const added = grantLabels(places?.data, placeWords(t))
  const defaults = grantLabels(places?.data, placeWords(t), true)
  const named = grantLabels(places?.data, placeWords(t), false)
  return (
    <>
      {asks.agent && (
        <p data-testid="panel-review-who">
          {role ? t('panel.willUseFor', { name: title, agent: name, role: titleOf(view.roles, role, language) }) : t('panel.willUse', { name: title, agent: name })}
        </p>
      )}
      {panel.planned.dropped.map(id => <p key={id} className="ao-note ao-warn-text">{t('panel.dropped', { agent: agentName(view, id), name: title })}</p>)}
      {asks.agent && data.setup && (
        <Block label={t('panel.reviewChanges', { name })} onChange={go('changes')} testId="panel-review-changes">
          {changes.map(c => <Line key={`${c.op}:${c.value}`} icon="plus">{agentChangeWords(c, t, title)}</Line>)}
          {changes.length === 0 && <Line icon="minus">{t('panel.noAgentChanges')}</Line>}
          {refused.length > 0 && <Line icon="close">{t('panel.notAllowed', { grants: list(refused.map(a => grantTitle(t, a.grant)), language) })}</Line>}
        </Block>
      )}
      {changes.some(c => c.op === 'appendInstructions') && <p className="ao-diff__new ao-diff" data-testid="panel-review-text">{panel.text.trim()}</p>}
      {asks.run && asks.agent && held.length > 0 && (
        <p className="ao-note" data-testid="panel-review-acts">{t('panel.onItsOwn', { name, grants: list(held.map(g => grantTitle(t, g)), language) })}</p>
      )}
      {stops && (
        <Callout tone="warn" testId="panel-stops" title={t('panel.stopsTitle')}
          actions={mayAllow
            ? <Button size="sm" disabled={panel.busy} onClick={() => panel.setTicks({ acts: [...panel.ticks.acts, 'act.addons'] })} data-testid="panel-allow">{t('panel.allow')}</Button>
            : <Aside href={editor(panel.agent)}>{t('setup.openAgent')}</Aside>}>
          <span className="ao-block">{t('panel.stopsText', { grant: grantTitle(t, 'act.addons') })}</span>
        </Callout>
      )}
      {asks.agent && (
        <Block label={t('panel.reviewTools')} onChange={go('tools')} testId="panel-review-tools">
          <Line icon="check">{t('panel.toolsRead', { count: facts.length - writes.length })}</Line>
          {writes.length > 0 && <Line icon="warning">{t('panel.toolsWrite', { count: writes.length, names: list(writes.map(f => f.title), language) })}</Line>}
          {own.length > 0 && <Line icon="lock">{t('panel.toolsPrivate', { names: list(own.map(f => f.title), language) })}</Line>}
        </Block>
      )}
      {steps.includes('reach') && (
        <Block label={t('panel.reviewReach')} onChange={go('reach')} testId="panel-review-reach">
          {defaults.length > 0 && <Line icon="send">{t('places.summary', { places: list(defaults, language) })}</Line>}
          {named.length > 0 && <Line icon="send">{t('places.only', { places: list(named, language) })}</Line>}
          {reach.connections.map(c => (
            <Line key={c.binding} icon="send">{routeWords(view, c, t, language)}</Line>
          ))}
          {asks.connection && reach.connections.length === 0 && added.length === 0 && <Line icon="minus">{t(asks.reminderConnection ? 'setup.connection.notChosenReminders' : 'setup.connection.notChosen')}</Line>}
          {reach.inbox && <Line icon="inbox">{t(asks.reminderInbox ? 'rail.inboxReminders' : 'rail.inbox')}</Line>}
          {reach.conversations && <Line icon="chat">{t('rail.conversations')}</Line>}
          {reach.toolCalls && <Line icon="book">{t('setup.toolCalls')}</Line>}
          {reach.model && <Line icon="cpu">{t('setup.change.model', { name: reach.model })}</Line>}
        </Block>
      )}
      {asks.connection && lost.length > 0 && !reach.inbox && (
        <Callout tone="warn" testId="panel-uncovered"
          actions={<Button size="sm" disabled={panel.busy} onClick={() => panel.setReach({ inbox: true })}>{t('panel.turnOnInbox')}</Button>}>
          {t(hasDestinations(view) ? 'connections.missing' : 'panel.uncovered', { purposes: list(lost, language) })}
        </Callout>
      )}
      {panel.delegationChanges.length > 0 && (
        <p className="ao-note" data-testid="panel-review-delta">{t('panel.delta', { changes: panel.delegationChanges.map(c => changeWords(c, view, t, language)).join('; ') })}</p>
      )}
      {panel.others.length > 0 && (
        <Callout tone="warn" testId="panel-confirm-others">
          {panel.others.map(id => (
            <span key={id} className="ao-block">
              {t('panel.confirmsOther', {
                agent: agentName(view, id),
                grants: list((data.choices[id]?.acts || []).map(g => grantTitle(t, g)), language) || t('delegation.none'),
              })}
            </span>
          ))}
          <label className="dk-choice ao-choice">
            <input type="checkbox" className="dk-check" checked={panel.confirmed} onChange={(e) => panel.setConfirmed(e.target.checked)} data-testid="panel-confirm-others-tick" />
            <span>{t('panel.confirmOthers')}</span>
          </label>
        </Callout>
      )}
      <p className="ao-note">{t(asks.agent ? (view.inheritTools ? 'rail.seesToolsFollows' : 'rail.seesTools') : 'rail.sees')}</p>
    </>
  )
}
