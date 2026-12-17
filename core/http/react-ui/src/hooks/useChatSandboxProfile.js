import { useCallback, useEffect, useRef, useState } from 'react'
import { chatSandboxProfileApi } from '../utils/api'
import { POLL_MS, draftProfileToSave, draftView, errorKey, needsPolling, withDraftChoice } from '../utils/chatSandboxProfile'

const empty = { applies: false, profiles: [] }

// The sandbox profile of a chat (GET /api/chats/{id}/sandbox-profile). A new
// chat with no id shows the default from the list of profiles, and setProfile
// only keeps the person's pick on the screen: saveDraft(id) sends it to the
// chat once it is created. While an image is pulled the view is read again
// every POLL_MS; the timer stops when no pull runs and when the page unmounts.
// A caller that creates the chat with the pick (chatsApi.create) reads it
// with draftPick instead. For a started chat setProfile changes the chat's choice and keeps the answer;
// the server restarts the sandbox at the next command.
export function useChatSandboxProfile(chatId, tick) {
  const [state, setState] = useState(empty)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [own, setOwn] = useState(0)
  const [choice, setChoice] = useState('')
  const latest = useRef({ state, choice, chatId })
  latest.current = { state, choice, chatId }
  const selectionRevision = useRef(0)
  const polling = needsPolling(state)

  useEffect(() => {
    let live = true
    // A GET started before an accepted PUT must not overwrite its response.
    const revision = selectionRevision.current
    const read = chatId ? chatSandboxProfileApi.get(chatId) : chatSandboxProfileApi.list().then(draftView)
    read
      .then(res => {
        if (!live || revision !== selectionRevision.current) return
        setState({ ...empty, ...res }); setLoaded(true)
      })
      .catch(() => {
        if (!live || revision !== selectionRevision.current) return
        setState(empty); setLoaded(true)
      })
    return () => { live = false }
  }, [chatId, tick, own])

  useEffect(() => {
    if (!polling) return undefined
    const id = setTimeout(() => setOwn(n => n + 1), POLL_MS)
    return () => clearTimeout(id)
  }, [chatId, polling, state])

  const setProfile = useCallback(async (profile) => {
    setError('')
    if (!chatId) { setChoice(profile); return }
    try {
      const res = await chatSandboxProfileApi.set(chatId, profile)
      if (latest.current.chatId !== chatId) return
      selectionRevision.current++
      setState({ ...empty, ...res })
    } catch (e) {
      setError(errorKey(e) || 'saveError')
    }
  }, [chatId])

  // The profile picked in the draft, when a new chat would not start with it,
  // else ''.
  const draftPick = useCallback(() => draftProfileToSave(latest.current.state, latest.current.choice), [])

  // Sends the profile picked in the draft to the chat just created. It returns
  // an error key, or '' when there was nothing to send or it was saved.
  const saveDraft = useCallback(async (id) => {
    const { state: list, choice: picked } = latest.current
    const profile = draftProfileToSave(list, picked)
    setChoice('')
    if (!id || !profile) return ''
    try {
      const res = await chatSandboxProfileApi.set(id, profile)
      // createChat may already have switched this hook to the new chat.
      // Otherwise its first GET on navigation will read the scheduled state.
      if (latest.current.chatId === id) {
        selectionRevision.current++
        setState({ ...empty, ...res })
      }
      return ''
    } catch (e) {
      return errorKey(e) || 'saveError'
    }
  }, [])

  const refresh = useCallback(() => setOwn(n => n + 1), [])
  const view = !chatId && state.draft ? withDraftChoice(state, choice) : state
  return { ...view, loaded, error, setProfile, refresh, saveDraft, draftPick }
}
