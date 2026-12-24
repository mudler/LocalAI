import { useCallback, useEffect, useState } from 'react'
import { chatActApi } from '../utils/api'

// The action requests of a chat (GET /api/chats/{id}/act-requests): calls that
// the agent's policy refused while the person watches. Read again when tick
// changes (an act_consent or act_card event) and after an answer.
export function useChatActRequests(chatId, tick) {
  const [requests, setRequests] = useState([])
  const [own, setOwn] = useState(0)

  useEffect(() => {
    if (!chatId) { setRequests([]); return undefined }
    let live = true
    chatActApi.list(chatId)
      .then((res) => { if (live) setRequests(res?.requests || []) })
      .catch(() => { if (live) setRequests([]) })
    return () => { live = false }
  }, [chatId, tick, own])

  const refresh = useCallback(() => setOwn(n => n + 1), [])
  return { requests, refresh }
}
