// Agents that paired instances share over P2P: the paths of the local proxy
// that talks to them, the request and the stream of a chat with one, and the
// rows of the admin's Share dialog. No React and no fetch, so a node test
// drives it.

const enc = encodeURIComponent

// The page that chats with a remote agent.
export const remoteAgentPath = (agent) => `/app/agents/remote/${enc(agent.peer_id)}/${enc(agent.share_id)}`

// The local proxy of a chat with a remote agent (POST, chat completions).
export const remoteChatPath = (peer, share) => `/api/p2p/remote-agents/${enc(peer)}/${enc(share)}/chat/completions`

// A remote agent as the list shows it: the answer of the server marks it.
export const isRemoteAgent = (agent) => agent?.remote === true

// The body of a chat completion from the turns so far. The owner instance
// runs the agent with its own model, so none is named. Turns with no text and
// turns that failed are left out.
export function chatRequest(turns) {
  const messages = (turns || [])
    .filter((m) => (m.role === 'user' || m.role === 'assistant') && !m.error && String(m.content || '').trim() !== '')
    .map((m) => ({ role: m.role, content: m.content }))
  return { stream: true, messages }
}

// Reads the text a stream has so far. `buffer` is what was left unread by the
// last call plus the new chunk; the answer has the text to add, whether the
// stream said [DONE], and the unread rest (a line not yet complete).
export function readStream(buffer) {
  const lines = String(buffer).split('\n')
  const rest = lines.pop()
  let text = ''
  let done = false
  let error = ''
  for (const raw of lines) {
    const line = raw.trim()
    if (!line.startsWith('data:')) continue
    const data = line.slice(5).trim()
    if (data === '[DONE]') { done = true; continue }
    try {
      const obj = JSON.parse(data)
      if (obj?.error) error = obj.error.message || String(obj.error)
      text += obj?.choices?.[0]?.delta?.content || ''
    } catch { /* a line that is not JSON says nothing */ }
  }
  return { text, done, error, rest }
}

// The shares of one saved agent.
export const sharesOfAgent = (shares, agentId) => (shares || []).filter((s) => s.agent_id === agentId)

// Where an agent is shared, in words the Share dialog fills in: 'all' for
// every paired peer, or the peer IDs.
export const shareScope = (share) => ((share?.peers || []).length === 0 ? 'all' : 'some')

// The request that shares an agent. No peers means every paired peer.
export function shareRequest(agent, peers) {
  return { agent_id: agent.id, name: agent.name, peers: [...(peers || [])] }
}

// A peer ID in or out of the picked ones.
export function togglePeer(picked, peer) {
  return picked.includes(peer) ? picked.filter((p) => p !== peer) : [...picked, peer]
}
