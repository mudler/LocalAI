import { agentName, bindingName, destinationChoices, keyWords, storedConnections, toolFacts, resourceNoun, runTools } from '../../../addons/delegationModel'

// Words that several parts of "Your setup" say about the same facts.

export const list = (items, language) => {
  try { return new Intl.ListFormat(language, { type: 'conjunction' }).format(items) } catch { return items.join(', ') }
}

export const bindingOf = (view, id) => (view?.bindings || []).find(b => b.id === id)

// The title of a declared role or purpose, in the add-on's own words.
export const titleOf = (declared, id, language) => keyWords((declared || []).find(k => k.id === id), 'title', language) || id

export const purposeWords = (view, ids, t, language) => (ids?.length
  ? list(ids.map(id => titleOf(view?.purposes, id, language)), language)
  : t('connections.everything'))

// The words of what a connection takes.
export const connectionWords = (view, c, t, language) => (c.every || c.purposes?.length ? purposeWords(view, c.purposes, t, language) : t('connections.nothing'))

export function routeWords(view, c, t, language, placed) {
  const b = bindingOf(view, c.binding)
  const name = bindingName(b) || t('setup.connection.gone')
  if (!view.purposes?.length) return name
  const route = t('rail.route', { purposes: connectionWords(view, c, t, language), name })
  return [route, destinationWords(b, c, t, language, placed)].filter(Boolean).join(' · ')
}

// placed is the places of the add-on: a saved channel that was confirmed as one
// is named with them and not here.
export function destinationWords(binding, grant, t, language, placed) {
  if (grant.default === undefined) return ''
  const chat = binding?.notifyLabel || binding?.notifyUsing?.chat
  const mode = grant.default
    ? (chat ? t('connections.defaultChat', { chat }) : t('connections.useDefault'))
    : t('connections.explicitOnly')
  const isPlace = (id) => (placed?.channels || []).some(r => r.binding === grant.binding && r.channel === id
    && (placed.grants || []).some(g => g.place === r.place))
  const saved = destinationChoices(binding, grant).filter(c => c.selected)
  const paused = saved.filter(c => c.unavailable && !isPlace(c.id))
  // A paused channel is said by its name; without one, only how many there are.
  const names = paused.map(c => binding?.channelNames?.[c.id] || (c.label !== c.id ? c.label : '')).filter(Boolean)
  const channels = [
    ...saved.filter(c => !c.unavailable).map(c => c.label),
    ...names.map(channel => t('connections.stale', { channel })),
    ...(paused.length > names.length ? [t('connections.stalePaused', { count: paused.length - names.length })] : []),
  ]
  return [mode, list(channels, language)].filter(Boolean).join(' · ')
}

// What to know before an add-on sends to a chat by default: who gets the
// messages, and that everyone there reads them. It names the resources of an
// add-on that has a word for them.
export function destinationWarning(view, chat, binding, t, language) {
  const word = resourceNoun(view?.resource, language)
  const values = { chat, connection: bindingName(binding), noun: word?.noun, plural: word?.plural }
  return t(word ? 'setup.sendsToNoun' : 'setup.sendsTo', values)
}

// The name of an act grant of an agent.
export const grantTitle = (t, grant) => t(`panel.act.${grant.replace(/^act\./, '')}.title`, { defaultValue: grant })

export function changeWords(change, view, t, language) {
  const name = change.agent ? agentName(view, change.agent) : ''
  const connection = () => bindingName(bindingOf(view, change.value)) || t('setup.connection.gone')
  switch (change.kind) {
    case 'agentAdded': return t('setup.change.agentAdded', { name })
    case 'agentRemoved': return t('setup.change.agentRemoved', { name })
    case 'followsAgent': return t('setup.change.followsAgent', { name })
    case 'followsList': return t('setup.change.followsList', { name })
    case 'toolsMore': return t('setup.change.toolsMore', { name, count: change.count })
    case 'toolsFewer': return t('setup.change.toolsFewer', { name, count: change.count })
    case 'roleGiven': return t('setup.change.roleGiven', { name, role: titleOf(view?.roles, change.role, language) })
    case 'roleTaken': return t('setup.change.roleTaken', { name, role: titleOf(view?.roles, change.role, language) })
    case 'binding': return t('setup.change.binding', { name: connection() })
    case 'purposes': return t('setup.change.purposes', { name: connection(), purposes: connectionWords(view, change, t, language) })
    case 'destinations': return [connection(), destinationWords(bindingOf(view, change.value), change, t, language)].join(' · ')
    case 'noBinding': return t('setup.change.noBinding', { name: connection() })
    case 'model': return change.value ? t('setup.change.model', { name: change.value }) : t('setup.change.noModel')
    default: return t(`setup.change.${change.kind}${change.on ? 'On' : 'Off'}`)
  }
}

export const toolTitle = (read, name, app) => {
  const tool = read?.tools.find(x => x.name === name)
  return tool ? toolFacts(tool, { addonId: app.id }).title : name
}

// How to word the connections or the inbox. `only` says that the add-on has no
// use of its own for them (asks.reminderConnection, asks.reminderInbox): 'only',
// LocalAI sends reminders there. Else 'resave' when the view says that this
// choice was made for reminders only (`waits`, its own flag): the add-on gets
// nothing until the person saves again. Else '', the add-on's own.
export const reminderChoice = (only, waits) => (only ? 'only' : waits ? 'resave' : '')

// What an add-on may do for the person now, as stored: one line each.
export function allowedLines({ view, choices, asks }, app, t, language, placed) {
  if (!view?.delegation) return []
  const out = []
  const kept = (view.delegatedAgents || []).filter(a => !a.agentGone)
  if (asks.agent && kept.length) {
    out.push({
      id: 'agents', icon: 'robot',
      title: t(asks.run ? 'rail.runs' : 'rail.readsFrom', { count: kept.length }),
      text: list(kept.map(a => agentName(view, a.agent)), language),
    })
    const on = (a) => runTools(choices[a.agent], a)
    const writes = kept.flatMap(a => (choices[a.agent]?.tools || []).filter(x => x.writes && on(a).includes(x.name)).map(x => toolTitle(choices[a.agent], x.name, app)))
    const counts = kept.map(a => t('rail.toolsFor', { count: on(a).length, name: agentName(view, a.agent) }))
    const unique = [...new Set(writes)]
    out.push({
      id: 'tools', icon: 'wrench', title: t(kept.some(a => a.toolMode === 'inherit') ? 'rail.toolsFollows' : 'rail.tools'),
      text: [list(counts, language), unique.length ? t('rail.writes', { count: unique.length, names: list(unique.slice(0, 4), language) }) : ''].filter(Boolean).join('. '),
    })
  }
  const connections = storedConnections(view)
  if (connections.length) {
    const reminds = reminderChoice(asks.reminderConnection, view.connectionsRemindersOnly)
    const where = connections.map(c => routeWords(view, c, t, language, placed)).join('; ')
    out.push({
      id: 'binding', icon: 'send', title: t(reminds ? 'rail.reminders' : 'rail.messages'),
      text: reminds === 'resave' ? `${where}. ${t('rail.remindersOnly')}` : where,
    })
  }
  if (view.model) out.push({ id: 'model', icon: 'cpu', title: t('rail.model'), text: view.model })
  if (view.toolCalls) out.push({ id: 'toolCalls', icon: 'book', title: t('setup.toolCalls'), text: t(kept.some(a => a.toolMode === 'inherit') ? 'rail.toolCallsFollows' : 'rail.toolCalls') })
  if (view.conversations) out.push({ id: 'conversations', icon: 'chat', title: t('rail.conversations'), text: t('rail.conversationsNote') })
  if (view.inbox) {
    const reminds = reminderChoice(asks.reminderInbox, view.inboxRemindersOnly)
    out.push({ id: 'inbox', icon: 'inbox', title: t(reminds ? 'rail.inboxReminders' : 'rail.inbox'), text: t(reminds === 'resave' ? 'rail.remindersOnly' : 'rail.inboxNote') })
  }
  return out
}
