import { useEffect, useRef, useState } from 'react'
import { chatReachApi } from '../utils/api'

// Where the data of a chat can go (GET /api/chats/{id}/reach), read again when
// key changes: the chat, its model and the switches of its tools (see
// reachKey in utils/chatReach.js). The server builds the chat's tool list to
// answer, so the hook waits a moment after a change and asks once.
//
// Before the chat exists (no chatId) draft, { model, agentId, switches },
// names the new chat and the answer comes from GET /api/chats/draft/reach.
//
// It returns { reach, loaded, failed }: reach is null until the first answer;
// failed is true when the last request did not answer, and the page then
// shows the level as not known.
const SETTLE_MS = 250

export function useChatReach(chatId, key, draft = null) {
  const [state, setState] = useState({ reach: null, loaded: false, failed: false })
  const draftRef = useRef(draft)
  draftRef.current = draft
  const draftOn = !chatId && !!draft?.model
  const shownFor = useRef(null)

  useEffect(() => {
    if (!chatId && !draftOn) { shownFor.current = null; setState({ reach: null, loaded: false, failed: false }); return undefined }
    // Another chat: the answer of the one before is not this one's.
    if (shownFor.current !== chatId) { shownFor.current = chatId; setState({ reach: null, loaded: false, failed: false }) }
    let live = true
    const timer = setTimeout(() => {
      const d = draftRef.current
      const read = chatId ? chatReachApi.get(chatId) : chatReachApi.draft(d.model, d.agentId, d.switches)
      read
        .then((res) => { if (live) setState({ reach: res, loaded: true, failed: false }) })
        .catch(() => { if (live) setState((s) => ({ reach: s.reach, loaded: true, failed: true })) })
    }, SETTLE_MS)
    return () => { live = false; clearTimeout(timer) }
  }, [chatId, draftOn, key])

  return state
}
