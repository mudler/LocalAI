import { useCallback, useEffect, useState } from 'react'
import { chatAgentsApi } from '../utils/api'
import { useProjectAttached } from './useProjectAttached'
import { CAP_CHAT } from '../utils/capabilities'
import { useChatDrafts } from './useChatDrafts'
import { useChatSwitches } from './useChatSwitches'
import { useChatPlugins } from './useChatPlugins'
import { useAuth } from '../context/AuthContext'
import { useModels } from './useModels'

// The state of the chat composer, shared by the chat page and Home: the draft
// (text and files, useChatDrafts), the model and the saved agent of a new
// chat, the chat models, the switches of the Tools and Skills menus
// (useChatSwitches, a draft before the chat exists) and what attaching and
// pasting a file do. components/chat/ChatComposer draws it.
//
//   chatId       the open chat, or null for a chat that does not exist yet
//   draftKey     where the draft of a new chat is kept: '' keeps it in memory
//                only (the empty chat); a key keeps its text across a reload
//                (Home)
//   activeChat   the open chat's record ({ model, agent_id }), or null
//   filesOn      files work on this server: attaching and the skills need it
//   initialModel, initialAgent   the model and the agent a new chat starts on
// projectId (setProjectId) is the project the new chat starts in; '' is none.
// pulledDraft (setPulledDraft) are the refs of shared projects it pulls in.
// pluginsOn: the files of the chats work, so the shared plugin packages can be
// read. A zero-retention chat takes no attachment (filesOn is false) but its
// plugins still contribute, so it passes pluginsOn on its own.
export function useChatComposer({ chatId = null, draftKey = '', userId, activeChat = null, filesOn = true, pluginsOn = filesOn, canAgents = false, initialModel = '', initialAgent = '' }) {
  const { user, sessionEpoch, hasFeature } = useAuth()
  const actorSession = JSON.stringify([user?.id ?? userId ?? null, sessionEpoch])
  // The id the draft is kept under (useChatDrafts): the chat, or draftKey.
  const draftId = chatId || draftKey || ''
  const drafts = useChatDrafts(draftId || null, userId)
  const { setFiles } = drafts
  const [draftModel, setDraftModel] = useState(initialModel)
  const [agentId, setAgentId] = useState(initialAgent)
  // The project a new chat starts in: the draft's own, forgotten with it.
  const [projectId, setProjectId] = useState('')
  // The shared projects the new chat pulls in (refs), pulled once it exists.
  const [pulledDraft, setPulledDraft] = useState([])
  const [agents, setAgents] = useState([])
  const { models, loading: modelsLoading } = useModels(CAP_CHAT)

  // Agents are best effort: a server without them leaves the picker out.
  useEffect(() => {
    let live = true
    if (canAgents) chatAgentsApi.list().then((r) => { if (live) setAgents(r.agents || []) }).catch(() => { if (live) setAgents([]) })
    return () => { live = false }
    // Read again for each chat: an agent may have been paused or resumed.
  }, [canAgents, chatId])

  const pickedAgent = agents.find((a) => a.id === (activeChat ? activeChat.agent_id : agentId))
  // The model of a new chat comes from the agent when it names one.
  const effectiveModel = activeChat ? activeChat.model : (pickedAgent?.model || draftModel)
  // What the chat's project attaches (the open chat's, or the project of the draft).
  const attached = useProjectAttached(chatId ? activeChat?.project_id : projectId)
  const switches = useChatSwitches(chatId, filesOn, chatId ? null : { model: effectiveModel, agentId }, actorSession, attached)
  // The plugins of the chat with the chat's switch, and their / commands.
  const plugins = useChatPlugins({ chatId, activeChat, agent: pickedAgent || null, enabled: pluginsOn && Boolean(hasFeature?.('plugins')), onChanged: switches.reloadSkills })

  // Files go to the server with the message that starts a turn and are saved
  // in the chat's folder of the workspace.
  const attach = useCallback((_kind, list) => {
    setFiles(prev => [...prev, ...list])
  }, [setFiles])

  const paste = useCallback((e) => {
    if (!filesOn) return
    const items = e.clipboardData?.items
    if (!items) return
    const images = Array.from(items)
      .filter(item => item.kind === 'file' && item.type.startsWith('image/'))
      .map(item => item.getAsFile())
      .filter(Boolean)
    if (images.length === 0) return
    // A pasted image attaches as a file rather than inserting into the text.
    // Clipboard images arrive unnamed or as "image.png"; give each a unique name.
    e.preventDefault()
    const stamp = Date.now()
    const named = images.map((file, i) => {
      const name = (file.name && file.name !== 'image.png')
        ? file.name
        : `pasted-image-${stamp}-${i + 1}.${(file.type.split('/')[1] || 'png').replace('+xml', '')}`
      return new File([file], name, { type: file.type })
    })
    setFiles(prev => [...prev, ...named])
  }, [filesOn, setFiles])

  return {
    drafts, draftId, draftModel, setDraftModel, agentId, setAgentId, projectId, setProjectId, pulledDraft, setPulledDraft, agents, pickedAgent, effectiveModel,
    models, modelsLoading, switches, plugins, attach, paste,
  }
}
