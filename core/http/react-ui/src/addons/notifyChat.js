// The notification chat of a connection, as the page of an add-on offers it.
// No React, so a node test drives it.
import { kindPageHref } from '../utils/chatConnectors.js'

// Where the person edits the connection that lacks a chat: the page of the
// add-on that serves its kind, open on that connection and on the setting.
// Without a running add-on for the kind, the list of connections.
export function notifyAddress(kinds, binding) {
  const k = (kinds || []).find(x => x.kind === binding?.kind)
  if (!k || !binding?.id) return '/app/chats/connectors'
  const href = kindPageHref(k)
  return `${href}${href.includes('?') ? '&' : '?'}binding=${encodeURIComponent(binding.id)}&notify=1`
}

// The chats to offer, the ones that a person sent from directly first: the
// host lists them in the order paired, allowed, place.
const ORDER = { paired: 0, allowed: 1, place: 2 }
export function notifyOptions(choices) {
  return [...(choices || [])]
    .filter(c => c && c.chat)
    .sort((a, b) => (ORDER[a.source] ?? 9) - (ORDER[b.source] ?? 9))
}

// The label of a choice: "Ada Example (123456)", or the ID alone.
export const notifyLabel = (c) => (c.name ? `${c.name} (${c.chat})` : c.chat)

// The chat a choice list starts on: a paired chat (the one proof that it is the
// person's own), or an allowed chat when it is the only choice. Anything else
// starts on nothing, so a person never saves a chat they did not pick.
export function defaultChat(choices) {
  const list = notifyOptions(choices)
  const paired = list.find(c => c.source === 'paired')
  if (paired) return paired.chat
  return list.length === 1 && list[0].source === 'allowed' ? list[0].chat : ''
}
