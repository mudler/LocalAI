import { useCallback, useEffect, useRef, useState } from 'react'
import { chatHostCommandsApi } from '../utils/api'
import { draftChoiceToSave, errorKey, withDraftChoice } from '../utils/chatHostCommands'

const empty = { available: false, allowed: false, selected: false, active: false }

// Where the commands of a chat run (GET /api/chats/{id}/host-commands). A new
// chat with no id reads what it may choose, and setEnabled only keeps the
// person's pick on the screen: saveDraft(id) sends it to the chat once it is
// created (a caller that creates the chat with the pick reads draftPick). For a
// started chat setEnabled changes the chat's choice and keeps the answer.
export function useChatHostCommands(chatId, tick) {
  const [state, setState] = useState(empty)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [choice, setChoice] = useState(false)
  const latest = useRef({ state, choice, chatId })
  latest.current = { state, choice, chatId }
  const revision = useRef(0)

  useEffect(() => {
    let live = true
    const seen = revision.current
    const read = chatId ? chatHostCommandsApi.get(chatId) : chatHostCommandsApi.draft()
    read
      .then(res => {
        // A GET started before an accepted PUT must not overwrite its answer.
        if (!live || seen !== revision.current) return
        setState({ ...empty, ...res }); setLoaded(true)
      })
      .catch(() => {
        if (!live || seen !== revision.current) return
        setState(empty); setLoaded(true)
      })
    return () => { live = false }
  }, [chatId, tick])

  const setEnabled = useCallback(async (enabled) => {
    setError('')
    if (!chatId) { setChoice(enabled); return }
    try {
      const res = await chatHostCommandsApi.set(chatId, enabled)
      if (latest.current.chatId !== chatId) return
      revision.current++
      setState({ ...empty, ...res })
    } catch (e) {
      setError(errorKey(e) || 'saveError')
    }
  }, [chatId])

  // Whether a new chat must start with the choice on.
  const draftPick = useCallback(() => draftChoiceToSave(latest.current.state, latest.current.choice), [])

  // Sends the choice made in the draft to the chat just created. It returns an
  // error key, or '' when there was nothing to send or it was saved.
  const saveDraft = useCallback(async (id) => {
    const { state: view, choice: picked } = latest.current
    setChoice(false)
    if (!id || !draftChoiceToSave(view, picked)) return ''
    try {
      const res = await chatHostCommandsApi.set(id, true)
      if (latest.current.chatId === id) {
        revision.current++
        setState({ ...empty, ...res })
      }
      return ''
    } catch (e) {
      return errorKey(e) || 'saveError'
    }
  }, [])

  const view = !chatId ? withDraftChoice(state, choice) : state
  return { ...view, loaded, error, setEnabled, draftPick, saveDraft }
}
