import { useCallback, useEffect, useRef, useState } from 'react'
import { chatEgressApi } from '../utils/api'
import { draftEgressView, draftPresetToSave, ruleKey } from '../utils/chatEgress'

const empty = { preset: 'off', ceiling: 'off', effective: 'off', applies: false, applies_reason: '', registries: [], allowed_hosts: [], rules: [], cards: [] }

// The network of a chat's isolated commands (GET /api/chats/{id}/egress), read
// again when tick changes (an egress_consent or egress_card event). setPreset,
// removeRule and answer change it on the server and keep the answer.
//
// Before the chat exists (no chatId) draft, { model, agentId, profilesApply },
// names the new chat: the view comes from GET /api/chats/draft/egress, setPreset
// only keeps the choice on the screen, and saveDraft(id) sends it to the chat
// once it is created. Without draft a chat with no id has no view.
export function useChatEgress(chatId, tick, draft = null) {
  const [state, setState] = useState(empty)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [own, setOwn] = useState(0)
  const [choice, setChoice] = useState('')
  const draftOn = !chatId && !!draft
  const draftModel = draft?.model || ''
  const draftAgent = draft?.agentId || ''
  const latest = useRef({ state, choice })
  latest.current = { state, choice }

  useEffect(() => {
    if (!chatId && !draftOn) { setState(empty); setLoaded(false); return undefined }
    let live = true
    const read = chatId ? chatEgressApi.get(chatId) : chatEgressApi.draft(draftModel, draftAgent)
    read
      .then((res) => { if (live) { setState({ ...empty, ...res }); setLoaded(true); setError('') } })
      .catch(() => { if (live) { setState(empty); setLoaded(!draftOn) } })
    return () => { live = false }
  }, [chatId, draftOn, draftModel, draftAgent, tick, own])

  const setPreset = useCallback(async (preset) => {
    setError('')
    if (!chatId) { setChoice(preset); return }
    try {
      const res = await chatEgressApi.setPreset(chatId, preset)
      setState({ ...empty, ...res })
    } catch (e) {
      setError(e.message || 'error')
    }
  }, [chatId])

  const denyDestination = useCallback(async (provider, host, port) => {
    if (!chatId || !provider) return
    setError('')
    try {
      await chatEgressApi.denyDestination(chatId, host, port, provider)
      setOwn(n => n + 1)
    } catch (e) { setError(e.message || 'error') }
  }, [chatId])

  const removeRule = useCallback(async rule => {
    setError('')
    try {
      if (rule.destination_deny) {
        if (!rule.provider) return
        await chatEgressApi.removeDestinationDenial(chatId, rule.host, rule.port, rule.provider)
      } else await chatEgressApi.deleteRule(chatId, rule.host, rule.port)
      setState(s => ({ ...s, rules: s.rules.filter(r => ruleKey(r) !== ruleKey(rule)) }))
    } catch (e) {
      setError(e.message || 'error')
    }
  }, [chatId])

  // Read the view again, for a card that was answered from somewhere else or
  // refused while the page showed it pending.
  const refresh = useCallback(() => setOwn(n => n + 1), [])

  // answer answers a card (an expired one too) and reads the state again: an
  // answer may add a rule.
  const answer = useCallback(async (id, decision) => {
    setError('')
    try {
      await chatEgressApi.consent(chatId, id, decision)
      const res = await chatEgressApi.get(chatId)
      setState({ ...empty, ...res })
    } catch (e) {
      setError(e.message || 'error')
    }
  }, [chatId])

  // The preset picked in the draft, when it differs from what a new chat starts
  // with and the limit admits it, else ''. A caller that creates the chat with
  // the pick uses it instead of saveDraft.
  const draftPick = useCallback(() => draftPresetToSave(latest.current.state, latest.current.choice), [])

  // Sends the preset picked in the draft to the chat just created. It returns
  // an error text, or '' when there was nothing to send or it was saved.
  const saveDraft = useCallback(async (id) => {
    const { state: res, choice: picked } = latest.current
    const preset = draftPresetToSave(res, picked)
    setChoice('')
    if (!id || !preset) return ''
    try {
      await chatEgressApi.setPreset(id, preset)
      return ''
    } catch (e) {
      return e.message || 'error'
    }
  }, [])

  const view = draftOn ? draftEgressView({ ...state }, Boolean(draft?.profilesApply), choice) : state
  return { ...view, loaded, error, setPreset, denyDestination, removeRule, refresh, answer, saveDraft, draftPick }
}
