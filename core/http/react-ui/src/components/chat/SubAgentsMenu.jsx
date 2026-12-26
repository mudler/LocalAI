/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { chatsApi } from '../../utils/api'
import Icon from '../Icon'
import { Button } from '../ui'
import { SwitchHead, SwitchPopover, SwitchStatus } from './SwitchList'
import { isWait, loopSummary, waitName } from '../../utils/chatLoops'

// The sub-agents a chat started: each is its own conversation that the server
// keeps and runs, also in the background while the parent goes on. The list
// comes from GET /api/chats/{id}/agents and is read again when one starts or
// ends (tick). A running one can be stopped; its transcript opens in place.
// The chip shows only when the chat has sub-agents. It is the popover of the
// Tools menu (SwitchPopover): the composer chip, with a green dot and the
// number running while any run, else the number of sub-agents. A sub-agent
// that is a job of a saved agent may wait for the person: it counts as running,
// and its question or change is answered here.
const WAITING = ['waiting_answer', 'waiting_approval']
const OPEN_JOB = ['running', ...WAITING]
// A job that ended without its result: the run of its worker may still read
// as done, which would pass for success.
const ENDED_JOB = ['stopped', 'failed', 'expired']
const isActive = (r) => r.running || OPEN_JOB.includes(r.handover?.state)

// One thing a job asks. Its text comes from an agent or an add-on, so it is
// only ever a text child.
function HandoverRequest({ request, onAnswer, onDecide }) {
  const { t } = useTranslation('chats')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const question = request.kind === 'question'
  const locked = busy || request.status !== 'open'
  const run = async (call) => {
    setBusy(true)
    try {
      await call()
    } finally {
      setBusy(false)
    }
  }
  const send = () => {
    if (text.trim() && !locked) run(() => onAnswer(request.code, text))
  }
  return (
    <div className="cx-subagents__request" data-testid="chat-subagent-request">
      <span className="cx-subagents__state">
        {t(question ? 'subAgents.question' : 'subAgents.change', { code: request.code })}
      </span>
      <div className="cx-subagents__asked">{request.text}</div>
      {!question && (
        // Outside the box that scrolls: the text above can be a cut summary,
        // and the person must see that before they approve.
        <div className="cx-subagents__whole">
          {request.connection && <span>{t('subAgents.connection', { name: request.connection })}</span>}
          <Link to="/app/addons">{t('subAgents.summaryOnly')}</Link>
        </div>
      )}
      {question ? (
        // No form: the list sits inside the composer's form, which a submit
        // would reach.
        <div className="cx-subagents__reply">
          <input
            className="dk-input"
            value={text}
            aria-label={t('subAgents.answerLabel')}
            placeholder={t('subAgents.answerLabel')}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
              e.preventDefault()
              send()
            }}
          />
          <Button size="sm" variant="primary" disabled={locked || !text.trim()} onClick={send}>{t('subAgents.send')}</Button>
        </div>
      ) : (
        <div className="cx-subagents__reply">
          <Button size="sm" variant="primary" disabled={locked} onClick={() => run(() => onDecide(request.code, true))}>{t('subAgents.approve')}</Button>
          <Button size="sm" disabled={locked} onClick={() => run(() => onDecide(request.code, false))}>{t('subAgents.deny')}</Button>
        </div>
      )}
    </div>
  )
}

export default function SubAgentsMenu({ chatId, tick = 0 }) {
  const { t } = useTranslation('chats')
  const [list, setList] = useState({ sub_agents: [], running: 0, background_limit: 0 })
  const [shown, setShown] = useState({}) // id -> transcript lines, or 'loading'
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    if (!chatId) return
    try {
      setList(await chatsApi.subAgents(chatId))
    } catch {
      setList({ sub_agents: [], running: 0, background_limit: 0 })
    }
  }, [chatId])
  useEffect(() => { setShown({}); setError('') }, [chatId])
  useEffect(() => { load() }, [load, tick])

  const runs = list.sub_agents || []
  if (!chatId || runs.length === 0) return null

  const active = runs.filter(isActive).length

  // A call that changes a run; the list is read again, so it shows what the
  // server says, also after a refusal.
  const act = async (call) => {
    setError('')
    try {
      await call()
    } catch (e) {
      setError(e.message)
    }
    await load()
  }
  const stop = (id) => act(() => chatsApi.stopSubAgent(chatId, id))
  const answer = (id, request, text) => act(() => chatsApi.answerSubAgent(chatId, id, request, text))
  const decide = (id, request, approve) => act(() => chatsApi.approveSubAgent(chatId, id, request, approve))
  const toggle = async (id) => {
    if (shown[id]) { setShown(s => ({ ...s, [id]: undefined })); return }
    setShown(s => ({ ...s, [id]: 'loading' }))
    try {
      const res = await chatsApi.subAgentMessages(chatId, id)
      const lines = (res.messages || []).filter(m => m.role === 'user' || m.role === 'assistant')
      setShown(s => ({ ...s, [id]: lines }))
    } catch (e) {
      setShown(s => ({ ...s, [id]: undefined }))
      setError(e.message)
    }
  }
  const state = (r) => {
    if (WAITING.includes(r.handover?.state)) return t('subAgents.waitingForYou')
    if (ENDED_JOB.includes(r.handover?.state)) return t(`subAgents.ended.${r.handover.state}`)
    return isActive(r) ? t('subAgents.running') : t(`status.${r.last_turn || 'done'}`, r.last_turn || '')
  }

  return (
    <SwitchPopover
      icon="robot"
      label={t('subAgents.label')}
      title={t('subAgents.title')}
      count={active > 0 ? active : runs.length}
      dot={active > 0}
      testId="chat-subagents"
      menuClassName="swl-menu--wide"
    >
      <SwitchHead title={t('subAgents.heading', { running: active, limit: list.background_limit })} />
      <div className="swl-list cx-subagents__list">
        {runs.map((r) => (
          <div key={r.id} className="cx-subagents__row" data-testid="chat-subagent">
            <span className="cx-subagents__title" title={r.title}>{r.title || t('subAgents.untitled')}</span>
            <span className="cx-subagents__acts">
              <button type="button" className="cx-link" aria-expanded={!!shown[r.id]} onClick={() => toggle(r.id)}>
                {shown[r.id] ? t('subAgents.hide') : t('subAgents.show')}
              </button>
              {isActive(r) && (
                <button type="button" className="cx-link cx-link--danger" onClick={() => stop(r.id)}>{t('subAgents.stop')}</button>
              )}
            </span>
            <span className="cx-subagents__state">{state(r)}</span>
            {r.loop && (
              <span className="cx-subagents__loop" data-testid="chat-subagent-loop">
                <Icon name={isWait(r.loop) ? 'hourglass' : 'repeat'} className="cx-subagents__loop-icon" />
                <span>
                  {isWait(r.loop)
                    ? (r.loop.watch.reason ? t('subAgents.waiting', { what: r.loop.watch.reason }) : waitName(t, r.loop.watch))
                    : t('subAgents.looping')}
                  {' · '}{loopSummary(t, r.loop, Date.now(), false)}
                </span>
              </span>
            )}
            {(r.handover?.requests || []).map(q => (
              <HandoverRequest
                key={q.code}
                request={q}
                onAnswer={(code, text) => answer(r.id, code, text)}
                onDecide={(code, approve) => decide(r.id, code, approve)}
              />
            ))}
            {shown[r.id] && (
              <div className="cx-subagents__log" data-testid="chat-subagent-log">
                {shown[r.id] === 'loading'
                  ? t('subAgents.loading')
                  : shown[r.id].length === 0
                    ? t('subAgents.empty')
                    : shown[r.id].map(m => `${m.role === 'user' ? t('subAgents.task') : t('subAgents.answer')}: ${m.text}`).join('\n\n')}
              </div>
            )}
          </div>
        ))}
      </div>
      <SwitchStatus error={error} failed={error} testId="chat-subagents-error" />
    </SwitchPopover>
  )
}
