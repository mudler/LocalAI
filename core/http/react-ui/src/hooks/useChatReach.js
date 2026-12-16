import { useEffect, useRef, useState } from 'react'
import { chatReachApi } from '../utils/api'
import { reachKey } from '../utils/chatReach'
import { reachSwitches, withDraftNetwork, withLocked } from '../utils/draftReach'
import { useProjectAttachedRead } from './useProjectAttached'

// Where the data of a chat can go (GET /api/chats/{id}/reach), read again when
// key changes: the chat, its model and the switches of its tools (see
// reachKey in utils/chatReach.js). The server builds the chat's tool list to
// answer, so the hook waits a moment after a change and asks once.
//
// Before the chat exists (no chatId) draft, { model, agentId, switches },
// names the new chat and the answer comes from GET /api/chats/draft/reach.
//
// It returns { reach, loaded, failed, answered }: reach is null until the
// first answer, answered is the key of the one shown;
// failed is true when the last request did not answer, and the page then
// shows the level as not known.
const SETTLE_MS = 250

const none = { reach: null, loaded: false, failed: false, answered: null }

export function useChatReach(chatId, key, draft = null) {
  const [state, setState] = useState(none)
  const draftRef = useRef(draft)
  draftRef.current = draft
  const draftOn = !chatId && !!draft?.model
  const shownFor = useRef(null)

  useEffect(() => {
    if (!chatId && !draftOn) { shownFor.current = null; setState(none); return undefined }
    // Another chat: the answer of the one before is not this one's.
    if (shownFor.current !== chatId) { shownFor.current = chatId; setState(none) }
    let live = true
    const timer = setTimeout(() => {
      const d = draftRef.current
      const read = chatId ? chatReachApi.get(chatId) : chatReachApi.draft(d.model, d.agentId, d.switches)
      read
        .then((res) => { if (live) setState({ reach: res, loaded: true, failed: false, answered: key }) })
        .catch(() => { if (live) setState((s) => ({ reach: s.reach, loaded: true, failed: true, answered: key })) })
    }, SETTLE_MS)
    return () => { live = false; clearTimeout(timer) }
  }, [chatId, draftOn, key])

  return state
}

// The reach of the chat that the composer is about to create, on Home and on
// the empty chat. It shows nothing while an answer for an older choice is the
// only one there is: that one may say safer than the truth.
//
//   model, agentId  the new chat's
//   projectId       the project it starts in; '' for none (incognito too)
//   switches        useChatSwitches() of the draft
//   egress          useChatEgress() of the draft: the picked network
export function useDraftReach({ enabled, model, agentId, projectId, switches, egress }) {
  const project = useProjectAttachedRead(enabled ? projectId : '')
  const on = enabled && Boolean(model)
  const off = (rows, keyOf) => (rows || []).filter((x) => x.off).map(keyOf)
  const key = !on ? '' : reachKey({
    model, agentId, builtins: switches.builtins, addons: switches.addons,
    mcpOff: off(switches.servers, (x) => x.name).concat(off(switches.connectors, (c) => `connector:${c.id}`)),
    egress,
  }) + JSON.stringify([projectId, project.attached])
  const read = useChatReach(null, key, on && project.known ? { model, agentId, switches: reachSwitches(switches.draftSwitches(), project.attached) } : null)
  if (on && project.failed) return { reach: null, loaded: true, failed: true }
  if (!on || !project.known || read.answered !== key) return { reach: null, loaded: false, failed: false }
  return { ...read, reach: withLocked(withDraftNetwork(read.reach, egress), switches) }
}
