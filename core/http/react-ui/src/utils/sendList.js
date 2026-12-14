// "Can send to" of an agent: the destinations it lists, and the permission to
// send in automations. The list is stored on the agent (send_to); the
// permission is the act.send act of the trigger and the grant of the same name
// of the agent. No React, so a node test drives it.
import { channelChoices } from './channelChoices.js'
import { CONNECTOR_GRANTS, setGrant } from './chatAgents.js'

export const ACT_SEND = 'act.send'

const list = (x) => (Array.isArray(x) ? x : [])
const approved = (b) => list(b?.channels).filter(c => c.approved)

// Whether a connection can be a destination at all: its kind runs and takes
// messages, and it has an agent. The server checks the same on save.
function receives(b, kinds) {
  const kind = list(kinds).find((k) => k.kind === b.kind)
  return !!kind && !kind.tool_only && !kind.agent_optional && !b.credentials_only
}

/** The approved channels that can be added to the list. */
export function sendChoices(sendTo, bindings, kinds) {
  return list(bindings).filter((b) => receives(b, kinds)).flatMap((b) => channelChoices(approved(b), list(sendTo).filter(d => d.connection === b.id).map(d => d.channel))
    .filter(c => !c.selected)
    .map(c => ({ connection: b.id, channel: c.id, name: b.name, label: c.label })))
}

/**
 * The rows of the stored list. state is ok, unchosen (from an imported file),
 * gone (no such connection), no_channel (removed or not approved), off, or
 * unavailable (the connection cannot receive messages now).
 */
export function sendRows(sendTo, bindings, kinds) {
  return list(sendTo).map((d) => {
    const b = list(bindings).find((x) => x.id === d.connection)
    const c = list(b?.channels).find((x) => x.id === d.channel)
    let state = 'ok'
    if (!d.connection) state = 'unchosen'
    else if (!b) state = 'gone'
    else if (!c?.approved) state = 'no_channel'
    else if (!receives(b, kinds)) state = 'unavailable'
    else if (!b.enabled) state = 'off'
    return { connection: d.connection, channel: d.channel, name: b?.name || '', label: c?.label || d.channel, addon: b?.addon || '', state }
  })
}

/** Whether the agent holds the grant to send in automations. */
export const sendAllowed = (agent) => list(agent?.builtins).includes(ACT_SEND)

/**
 * The grants list of an agent with "May send during automations" set. An agent
 * without a list has the connector grants by default, so they are written with
 * the new one: the switch must not turn them off.
 */
export function setMaySend(builtins, on) {
  if (!on) return setGrant(builtins, ACT_SEND, false)
  return setGrant(list(builtins).length ? builtins : CONNECTOR_GRANTS, ACT_SEND, true)
}

/** The switch of an automation: on by its own act, allowed by its agent. */
export function sendState(acts, agent) {
  return { on: list(acts).includes(ACT_SEND), allowed: !agent || sendAllowed(agent) }
}

/**
 * The body that grants act.send to a saved agent and changes nothing else: the
 * fields a write without them would clear are repeated, the rest are left out
 * so the server keeps them. An agent without a permission list has the
 * connector grants by default, so they are written with the new one.
 */
export function allowSendBody(agent) {
  const body = {}
  for (const k of ['name', 'description', 'instructions', 'model', 'mcp_servers', 'addons', 'collections', 'skills', 'plugins', 'network', 'sandbox_profile']) {
    if (agent[k] !== undefined) body[k] = agent[k]
  }
  body.builtins = setMaySend(agent.builtins, true)
  return body
}
