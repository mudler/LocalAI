import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate, useOutletContext, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { apiUrl } from '../utils/basePath'
import { p2pAgentsApi } from '../utils/api'
import { chatRequest, readStream, remoteChatPath } from '../utils/remoteAgents'
import { shortPeer } from '../utils/p2p'
// eslint-disable-next-line no-unused-vars
import { Button, Callout, Page, PageHeader } from '../components/ui'
// eslint-disable-next-line no-unused-vars
import { Chip } from '../components/agents/AgentBits'
import '../pages/agents.css'
import '../components/agents/remoteagents.css'

// A chat with an agent that a paired instance shares. The chat runs on the
// owner with its own model and instructions; this instance only relays it, so
// the turns are kept here, in the page, and nothing is saved.
export default function RemoteAgentChat() {
  const { peer, share } = useParams()
  const { addToast } = useOutletContext() || {}
  const navigate = useNavigate()
  const { t } = useTranslation(['agents', 'common'])
  const [agent, setAgent] = useState(null)
  const [turns, setTurns] = useState([])
  const [input, setInput] = useState('')
  const [busy, setBusy] = useState(false)
  const abortRef = useRef(null)

  useEffect(() => {
    let live = true
    p2pAgentsApi.remote()
      .then(list => { if (live) setAgent((list || []).find(a => a.peer_id === peer && a.share_id === share) || false) })
      .catch(() => { if (live) setAgent(false) })
    return () => { live = false }
  }, [peer, share])
  useEffect(() => () => abortRef.current?.abort(), [])

  const patchLast = useCallback((fn) => setTurns(prev => prev.map((m, i) => (i === prev.length - 1 ? fn(m) : m))), [])

  const send = async (e) => {
    e.preventDefault()
    const text = input.trim()
    if (!text || busy) return
    const history = [...turns, { role: 'user', content: text }]
    setTurns([...history, { role: 'assistant', content: '' }])
    setInput('')
    setBusy(true)
    const ctl = new AbortController()
    abortRef.current = ctl
    try {
      const res = await fetch(apiUrl(remoteChatPath(peer, share)), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(chatRequest(history)),
        signal: ctl.signal,
      })
      if (!res.ok) {
        const body = await res.json().catch(() => null)
        throw new Error(body?.error?.message || `HTTP ${res.status}`)
      }
      const reader = res.body.getReader()
      const decoder = new TextDecoder()
      let rest = ''
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        const out = readStream(rest + decoder.decode(value, { stream: true }))
        rest = out.rest
        if (out.error) throw new Error(out.error)
        if (out.text) patchLast(m => ({ ...m, content: m.content + out.text }))
      }
    } catch (err) {
      if (err?.name !== 'AbortError') {
        patchLast(m => (m.content ? { ...m, error: true } : { ...m, content: t('remote.failed', { message: err.message }), error: true }))
        addToast?.(t('remote.failed', { message: err.message }), 'error')
      }
    } finally {
      setBusy(false)
    }
  }

  const name = agent?.name || t('remote.title')
  return (
    <Page width="medium" className="ag-page">
      <PageHeader
        title={name}
        supporting={agent ? t('remote.supporting', { instance: agent.instance || shortPeer(peer) }) : t('remote.subtitle')}
        actions={<Button variant="ghost" icon="arrow-left" onClick={() => navigate('/app/agents')}>{t('remote.back')}</Button>}
      />
      {agent === false ? (
        <Callout tone="error">{t('remote.gone')}</Callout>
      ) : (
        <div className="rc-chat" data-testid="remote-agent-chat">
          {agent && <Chip icon="share" testId="remote-agent-badge">{t('remote.badge', { instance: agent.instance || shortPeer(peer) })}</Chip>}
          <div className="rc-chat__log" aria-live="polite">
            {turns.length === 0 && <p className="ag-muted">{t('remote.empty')}</p>}
            {turns.map((m, i) => (
              <div key={i} className="rc-msg" data-role={m.role} data-error={m.error ? 'true' : undefined}>{m.content}</div>
            ))}
          </div>
          <form className="rc-chat__form" onSubmit={send}>
            <textarea
              className="dk-input rc-chat__input"
              rows={2}
              value={input}
              onChange={e => setInput(e.target.value)}
              onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey) send(e) }}
              placeholder={t('remote.placeholder')}
              aria-label={t('remote.placeholder')}
              data-testid="remote-agent-input"
            />
            <Button variant="primary" type="submit" icon="send" disabled={busy || !input.trim() || !agent}>{t('remote.send')}</Button>
          </form>
        </div>
      )}
    </Page>
  )
}
