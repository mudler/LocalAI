import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { chatsApi, chatLoopsApi, chatProjectsApi } from '../utils/api'
import { eventPayload, retryDelay, resumeUrl } from '../utils/streamRetry'
import { emptyLive, liveSteps, foldMs, reasoningDelta, textDelta, toolStart, toolProgress, toolEnd, cardResult, cardFromMessages, liveCardWanted, consentAsk } from '../utils/chatLive'
import { notifyTurnEnd } from './useWorkspaceFeed'
import { pushUsage } from '../utils/chatFoot'
import { inferenceCall } from '../utils/inferenceCall'
import { savedFailure } from '../utils/chatFailure'
import { newOptimistic, adoptedSeq } from '../utils/optimisticSend'
import { emitSound } from '../utils/soundBus'
import { rememberIncognitoChat, setIncognitoMarker } from '../utils/incognito'
import { createTokenBuffer } from '../utils/tokenBuffer'
import { PROPOSAL_SETTLED } from '../utils/proposalSettled'

// Every event kind the server sends. EventSource needs one listener per name.
const EVENT_KINDS = [
  'turn_start', 'text', 'reasoning', 'tool_start', 'tool_progress', 'tool_end', 'checkpoint',
  'turn_end', 'error', 'pending_delivered', 'pending', 'sub_agent_started', 'sub_agent_done', 'compacted',
  'usage', 'trigger_proposed', 'files', 'host_exec_consent', 'egress_consent', 'egress_card',
  'inference_started', 'inference_routed', 'inference_finished',
  'paused', 'loops', 'cleared', 'goal', 'dock', 'posted', 'resync', 'handover',
]

// One list for every render without waiting messages: useTakenLines compares it.
const NO_PENDING = Object.freeze([])
// How long a message that was not sent takes to leave (the fade in chat.css).
const RETRACT_MS = 240
const RECONNECT_MS = 1000 // first wait; it doubles up to 30 s
const SETTLE_READS = 8
const SETTLE_MS = 250
const LOST_AFTER_MS = 2000 // a stream down this long shows as reconnecting

// State of the chats the server keeps: the list, one open chat with its
// transcript and waiting messages, and the live events of a running turn.
//
// Events are live only. The transcript is the record, so the hook reads it
// again whenever something that changes it happens (a turn starts or ends, a
// waiting message reaches the model) and whenever the stream reconnects.
//
// The live turn stays on screen until the transcript that holds it has been
// read, and both change in one step (chatLive.js draws them as one list), so
// nothing flickers, shows twice or remounts at the end of a turn. An MCP App is
// shown as soon as its tool call ends: the event names the transcript line of
// the call and the hook reads that one line for the input and the result.
//
// seed ({ id, detail }) opens a chat the page already knows, such as the one
// Home just created (composerHandoff): the first render has it open, and the
// stream and the transcript are read after, with nothing cleared in between.
export function useServerChat({ seed = null } = {}) {
  const [chats, setChats] = useState([])
  // Unknown until the list answers; only an explicit false shows the notice.
  const [persistent, setPersistent] = useState(true)
  const [imageModel, setImageModel] = useState('')
  // The server's incognito setting ({ policy, max_level }), null until the
  // list answers or when the server does not say.
  const [incognitoSetting, setIncognitoSetting] = useState(null)
  const [files, setFiles] = useState({ on: true, reason: '' })
  // The chat this page created and the last turn it saw start ({ chat, turn }):
  // what the preview pane counts as new does not depend on when the page reads
  // the chat (see useChatPreviewPane).
  const [madeHere, setMadeHere] = useState(null)
  const [startedTurn, setStartedTurn] = useState(null)
  const [activeId, setActiveId] = useState(() => seed?.id ?? null)
  const [detail, setDetail] = useState(() => seed?.detail ?? null)
  const [messages, setMessages] = useState([])
  // The message being sent, drawn before the server has it (utils/optimisticSend.js).
  const [sending, setSending] = useState(null)
  const [live, setLive] = useState(emptyLive)
  const liveRef = useRef(live)
  liveRef.current = live
  const [notes, setNotes] = useState([])
  const [inference, setInference] = useState(null)
  // What the last model request used ({ used, limit, completion,
  // tokens_per_second }). The server does not keep it: a reload has none until
  // the next request.
  const [usage, setUsage] = useState(null)
  // The usage of the requests seen since the chat was opened (the last 10),
  // for the average speed of the status line.
  const [usageHistory, setUsageHistory] = useState([])
  // How long the turn the page saw start waited for its first streamed piece,
  // in ms. Null until then, and for a turn that started before the page
  // connected.
  const [firstTokenMs, setFirstTokenMs] = useState(null)
  // Counts the sub-agent starts and ends, the trigger proposals and the
  // changes to the chat's files, so the panels that list them read the server
  // again.
  const [ticks, setTicks] = useState({ subAgents: 0, proposals: 0, files: 0, egress: 0 })
  const [error, setErrorText] = useState('')
  // Why the last turn failed ({ code, model, retry, detail, text }), when the
  // server said. It lives and dies with the error text.
  const [failure, setFailure] = useState(null)
  const setError = useCallback((message) => {
    setErrorText(message)
    if (!message) setFailure(null)
  }, [])
  // A chat opened from its address is being read from the first frame, so the
  // page shows the thread's placeholder and not an empty chat.
  const [loading, setLoading] = useState(() => Boolean(seed?.id))
  // The step limit the last turn of the open chat reached, from its paused
  // event. Zero when the page did not see the event (a reload): the footer
  // then says "at the step limit" without the number.
  const [pausedSteps, setPausedSteps] = useState(0)

  const sourceRef = useRef(null)
  const sendingRef = useRef(null)
  const messagesRef = useRef([])
  messagesRef.current = messages
  const reconnectRef = useRef(null)
  // True while the event stream has been down for more than a moment. A short
  // break (the browser reconnects at once) does not show.
  const [reconnecting, setReconnecting] = useState(false)
  const lostRef = useRef(null)
  const activeRef = useRef(seed?.id ?? null)
  const seedRef = useRef(seed)
  // Whether the last read of the open chat said a turn runs.
  const runningRef = useRef(false)
  // Whether a message sent now goes behind a turn or behind waiting messages.
  const queuesRef = useRef(false)
  queuesRef.current = Boolean(detail?.running || detail?.pending?.length)
  const attemptRef = useRef(0)
  // The id of the last event of the open chat's stream, {chat, id}: a reconnect asks for what follows it.
  const lastEventRef = useRef(null)
  // SSE handlers can run back to back before React renders. Make terminal
  // guards and the footer read the same accepted run, even during replay.
  const inferenceRef = useRef(null)
  const track = useCallback((kind, payload) => {
    const next = inferenceCall(inferenceRef.current, kind, payload)
    inferenceRef.current = next
    setInference(next)
  }, [])
  // Counts the turns started, so that the end of one turn does not clear the
  // live view of the next.
  const epochRef = useRef(0)
  // The pace of the streamed pieces, read by the status line at its own rate
  // so a fast stream does not render it for every piece. Times in ms:
  //   turnAt     the turn_start the page saw
  //   firstAt    the first piece of that turn
  //   reqAt      the first piece of the current model request
  //   lastAt     the latest piece
  //   reqChunks  the pieces of the current request
  const paceRef = useRef({ turnAt: 0, firstAt: 0, reqAt: 0, lastAt: 0, reqChunks: 0 })
  const piece = useCallback(() => {
    const p = paceRef.current
    const now = Date.now()
    if (p.turnAt && !p.firstAt) {
      p.firstAt = now
      setFirstTokenMs(now - p.turnAt)
    }
    if (!p.reqAt) { p.reqAt = now; p.reqChunks = 0 }
    p.lastAt = now
    p.reqChunks++
  }, [])
  // A tool call or the end of a request starts a new request: its pace
  // starts again.
  const newRequest = () => { const p = paceRef.current; p.reqAt = 0; p.lastAt = 0; p.reqChunks = 0 }

  // A token per setLive copies the whole answer and redraws the chat a token at
  // a time. The buffer collects the pieces and hands them over at most once a
  // frame, so the cost follows what the screen can paint.
  //
  // The instance lives in a ref, not in a memo: React may drop a memo cache and
  // build a second buffer, losing whatever the first still held. It is created
  // once, on the first render.
  //
  // The phase is the kind of the last piece pushed: a flush runs a frame later,
  // so the handler sets it and the flush reads it.
  const phaseRef = useRef('')
  const bufferRef = useRef(null)
  if (bufferRef.current === null) {
    bufferRef.current = createTokenBuffer({
      onFlush: (delta) => {
        const phase = phaseRef.current
        setLive(l => {
          let next = l
          if (delta.reasoning) next = reasoningDelta(next, delta.reasoning)
          if (delta.text) next = textDelta(next, delta.text)
          next = { ...next }
          if (phase) next.phase = phase
          return next
        })
      },
    })
  }
  const buffer = bufferRef.current

  const refreshList = useCallback(async () => {
    try {
      // Sub-agent runs belong to their parent; the list shows chats only. The
      // server leaves the runs out before it applies the limit (200 is its
      // maximum); the filter stays for a server that does not know kind.
      //
      // The chats a person started and the others are read apart, each with its
      // own limit, so a burst of chats from a connector or a trigger cannot push
      // the person's chats out of the page. A failed read of the others leaves
      // them out: the list is a shortcut, the person's chats are the record.
      const [data, others] = await Promise.all([
        chatsApi.list(200, 'chat', 'person'),
        chatsApi.list(200, 'chat', 'automated').catch(() => null),
      ])
      const seen = new Set()
      const all = [...(data.conversations || []), ...(others?.conversations || [])]
        .filter(c => c.kind !== 'subagent' && !seen.has(c.id) && seen.add(c.id))
      setChats(all)
      setPersistent(data.persistent !== false)
      setFiles({ on: data.files !== false, reason: data.files_reason || '' })
      setImageModel(data.image_model || '')
      setIncognitoSetting(data.incognito || null)
    } catch (e) {
      setError(e.message)
    }
  }, [setError])

  // Reads the chat again. It answers 'gone' when the server no longer has it
  // (deleted in another tab), which ends the stream: there is nothing to follow.
  // With endEpoch (the epoch of a turn that ended) the live view is dropped in
  // the same step as the transcript is replaced, unless a newer turn has started.
  const refreshChat = useCallback(async (id, endEpoch) => {
    const readEpoch = endEpoch ?? epochRef.current
    const endLive = () => {
      if (endEpoch !== undefined && endEpoch === epochRef.current) setLive(emptyLive())
    }
    try {
      const [d, m] = await Promise.all([chatsApi.get(id), chatsApi.messages(id)])
      if (activeRef.current !== id || readEpoch !== epochRef.current) return 'stale'
      setDetail(d)
      if (!d?.running && ['failed', 'interrupted', 'stopped'].includes(d?.last_turn)) {
        track('stop')
      }
      runningRef.current = Boolean(d?.running)
      // The answer that takes over a live turn that was folded does not rise in
      // again: it is the same place on the page.
      const list = m.messages || []
      const last = list.length - 1
      const handOver = endEpoch !== undefined && liveRef.current.ended && list[last]?.role === 'assistant'
      // The server does not keep which calls failed, so the page carries the
      // count from the live turn to the line of the record, for this view.
      const failedCalls = handOver ? liveRef.current.tools.filter(x => x.state === 'failed').length : 0
      setMessages(handOver ? list.map((x, i) => (i === last ? { ...x, settled: true, failedCalls } : x)) : list)
      endLive()
      return 'ok'
    } catch (e) {
      if (activeRef.current !== id || readEpoch !== epochRef.current) return 'stale'
      setError(e.message)
      endLive()
      return e?.status === 404 ? 'gone' : 'error'
    }
  }, [setError, track])

  // A change the chat left waiting was decided in the approval frame: the
  // server noted it in the chat, so the transcript is read again (not during a
  // turn, whose own end reads it).
  useEffect(() => {
    const on = () => {
      const id = activeRef.current
      if (id && !runningRef.current) refreshChat(id)
    }
    globalThis.addEventListener?.(PROPOSAL_SETTLED, on)
    return () => globalThis.removeEventListener?.(PROPOSAL_SETTLED, on)
  }, [refreshChat])

  const refreshDetail = useCallback(async (id) => {
    try {
      const d = await chatsApi.get(id)
      if (activeRef.current === id) setDetail(d)
    } catch (e) {
      if (activeRef.current === id) setError(e.message)
    }
  }, [setError])

  const closeStream = useCallback(() => {
    // Pieces still pending belong to the stream being closed: drop them, a new
    // stream reads the transcript from its own place.
    buffer.cancel()
    clearTimeout(reconnectRef.current)
    reconnectRef.current = null
    if (sourceRef.current) {
      sourceRef.current.close()
      sourceRef.current = null
    }
  }, [buffer])

  const connect = useCallback((id, resume = false) => {
    closeStream()
    if (!resume) {
      lastEventRef.current = null
      track('resync')
    }
    const source = new EventSource(resumeUrl(chatsApi.eventsUrl(id), lastEventRef.current, id))
    sourceRef.current = source

    // A turn that failed says so once: the error, not the end of the turn, sounds.
    let turnFailed = false
    const on = {
      inference_started: e => {
        // A subscriber may join after turn_start.
        const previous = inferenceRef.current?.run
        track('inference_started', e)
        if (inferenceRef.current?.run !== previous) {
          // Supersede any transcript read still settling the previous run.
          epochRef.current++
          setDetail(d => (d ? { ...d, running: true } : d))
          refreshChat(id)
        }
      },
      inference_routed: e => track('inference_routed', e),
      inference_finished: e => track('inference_finished', e),
      turn_start: (e, eventId) => {
        // Stamped SSE ids are <run>.<sequence>.
        track('turn_start', { run_id: e.run_id || eventId?.match(/^(.+)\.\d+$/)?.[1] })
        turnFailed = false
        // A new turn: whatever the last one still had pending is not this one's.
        buffer.cancel()
        epochRef.current++
        if (e.turn) setStartedTurn({ chat: id, turn: e.turn })
        setError('')
        paceRef.current = { turnAt: Date.now(), firstAt: 0, reqAt: 0, lastAt: 0, reqChunks: 0 }
        setFirstTokenMs(null)
        setPausedSteps(0)
        setLive(emptyLive())
        setDetail(d => (d ? { ...d, running: true } : d))
        refreshChat(id)
      },
      // The buffer keeps one text and one reasoning, not their order. Reasoning
      // after text closes a round (reasoningDelta), so a change of kind hands
      // over what came before it first.
      text: (e) => { piece(); if (phaseRef.current !== 'text') buffer.flush(); phaseRef.current = 'text'; buffer.push('text', e.text || '') },
      reasoning: (e) => { piece(); if (phaseRef.current !== 'reasoning') buffer.flush(); phaseRef.current = 'reasoning'; buffer.push('reasoning', e.text || '') },
      // Every handler that changes the shape of the live turn flushes first, so
      // the words that came before it are not drawn after it.
      tool_start: (e) => { buffer.flush(); newRequest(); setLive(l => ({ ...toolStart(l, e.tool), phase: 'tool' })) },
      tool_progress: (e) => setLive(l => toolProgress(l, e.tool)),
      tool_end: (e) => {
        buffer.flush()
        setLive(l => ({ ...toolEnd(l, e.tool), phase: 'after-tool' }))
        // The call ended, so a card kept with the chat is answered.
        setDetail(d => (d?.host_consent ? { ...d, host_consent: undefined } : d))
        if (!liveCardWanted(e.tool)) return
        // The event holds the reference of the app only. The line of the call has
        // the input and the result: read that one line, then show the app.
        const seq = e.tool.seq
        chatsApi.card(id, seq)
          .then((lines) => cardFromMessages(lines, seq), () => null)
          .then((card) => { if (activeRef.current === id) setLive(l => cardResult(l, seq, card)) })
      },
      pending_delivered: () => refreshChat(id),
      // A waiting message is being edited, was changed or was removed.
      pending: () => refreshDetail(id),
      // The server cannot give the events that were missed: read the record.
      resync: () => { track('resync'); refreshChat(id) },
      // A compaction during a turn is the chat's own and shows as a note; one
      // the person asked for (/compact) runs with no turn and is a line of the
      // transcript. Either way the meter shows the smaller context.
      compacted: (e) => {
        setUsage(u => (u ? { ...u, used: e.after } : u))
        if (runningRef.current) setNotes(n => [...n, { kind: 'compacted', before: e.before, after: e.after }])
        else refreshChat(id)
      },
      // The context was cleared (here or in another tab): the transcript has
      // the divider and the model starts fresh.
      cleared: () => {
        setUsage(u => (u ? { ...u, used: 0 } : u))
        refreshChat(id)
      },
      // An add-on posted a message, or one of its actions was answered.
      posted: () => refreshChat(id),
      paused: (e) => setPausedSteps(e.steps || 0),
      // The goal changed, here or in another tab: the chat carries it and the
      // transcript its line.
      goal: () => refreshChat(id),
      // The dock changed: a page was docked here, in another tab or by the
      // assistant. The chat's detail carries it.
      dock: () => refreshDetail(id),
      // The loops of the chat changed (in this tab, another one, or a run).
      loops: () => refreshDetail(id),
      sub_agent_started: () => setTicks(t => ({ ...t, subAgents: t.subAgents + 1 })),
      // A sub-agent's job asks something, or what it asked was settled.
      handover: () => setTicks(t => ({ ...t, subAgents: t.subAgents + 1 })),
      sub_agent_done: (e) => {
        setNotes(n => [...n, { kind: 'subAgentDone', title: e.text || '' }])
        setTicks(t => ({ ...t, subAgents: t.subAgents + 1 }))
      },
      usage: (e) => {
        if (!e.usage) return
        newRequest()
        setUsage(e.usage)
        setUsageHistory(h => pushUsage(h, e.usage))
      },
      trigger_proposed: () => { setTicks(t => ({ ...t, proposals: t.proposals + 1 })); emitSound('approval') },
      files: () => setTicks(t => ({ ...t, files: t.files + 1 })),
      // The network of the chat's isolated commands changed: a card asked or
      // was answered, or the preset or a rule changed. The network panel and
      // the cards read the chat's network again.
      egress_consent: () => setTicks(t => ({ ...t, egress: t.egress + 1 })),
      egress_card: () => setTicks(t => ({ ...t, egress: t.egress + 1 })),
      // A command of the built-in bash waits for a yes (chats_host_exec ask).
      host_exec_consent: (e) => { if (e.ids?.[0]) { buffer.flush(); setLive(l => consentAsk(l, id, e.ids[0], e.text)); emitSound('approval') } },
      error: (e) => {
        track('error')
        buffer.flush()
        if (!e.text) return
        setError(e.text)
        // Only the error that ended the turn has a code.
        if (e.code) {
          setFailure({ code: e.code, model: e.model || '', retry: e.retry || 0, detail: e.detail || '', backend: e.backend || '', text: e.text })
          turnFailed = true
          emitSound('error')
        }
      },
      turn_end: async (e) => {
        track('turn_end', e)
        // The last words of the turn go on screen before the record replaces it.
        buffer.flush()
        notifyTurnEnd()
        if (!turnFailed) emitSound('replyDone')
        turnFailed = false
        // The live turn folds into its line first (see StreamingFlow). The
        // record replaces it only after the fold has settled, and it has that
        // line already, so the thread moves once and does not jump.
        const epoch = epochRef.current
        if (liveSteps(liveRef.current).steps.length > 0) {
          setLive(l => ({ ...l, ended: true, endedAt: Date.now() }))
          await new Promise(r => setTimeout(r, foldMs()))
        }
        // The server publishes the end of a turn just before it records it, so
        // a read at once can still say running. Read again, a few times, until
        // the record agrees, unless a new turn started meanwhile.
        try {
          for (let i = 0; i < SETTLE_READS; i++) {
            const d = await refreshChat(id, epoch)
            if (d !== 'ok' || epochRef.current !== epoch || !runningRef.current) break
            await new Promise(r => setTimeout(r, SETTLE_MS))
          }
        } finally {
          // The record holds the turn now, and a piece that slipped in while the
          // loop waited is in that read. Flushing it onto the cleared live turn
          // would draw it twice. A piece of a turn that started meanwhile is
          // not in that read: it stays.
          if (epochRef.current === epoch) buffer.cancel()
        }
        refreshList()
      },
    }
    for (const kind of EVENT_KINDS) {
      source.addEventListener(kind, (ev) => {
        if (activeRef.current !== id || sourceRef.current !== source) return
        // The browser fires its own "error" event when the connection breaks:
        // it has no data and is not the server's error event.
        const payload = eventPayload(ev)
        if (!payload) return
        // A reaper or remote owner can announce an older run after a new one
        // starts. Ignore it before updating the replay cursor, sounds or UI.
        if ((kind === 'turn_end' || kind === 'error') && payload.run_id && inferenceRef.current?.run && payload.run_id !== inferenceRef.current.run) return
        if (ev.lastEventId) lastEventRef.current = { chat: id, id: ev.lastEventId }
        on[kind]?.(payload, ev.lastEventId)
      })
    }
    source.onopen = () => {
      if (sourceRef.current !== source) return
      attemptRef.current = 0
      clearTimeout(lostRef.current)
      lostRef.current = null
      setReconnecting(false)
    }
    source.onerror = (ev) => {
      if (eventPayload(ev) || sourceRef.current !== source) return
      track('disconnect')
      // A reconnect asks for the events after the last id (see resumeUrl) and
      // reads the transcript again; a resync event says the ask was too old.
      // The pieces already here stay on screen until that read.
      buffer.flush()
      source.close()
      if (sourceRef.current === source) sourceRef.current = null
      if (activeRef.current !== id) return
      if (lostRef.current === null) lostRef.current = setTimeout(() => setReconnecting(true), LOST_AFTER_MS)
      reconnectRef.current = setTimeout(async () => {
        if (activeRef.current !== id) return
        // Read first: a chat deleted in another tab answers 404 and the stream stops.
        const state = await refreshChat(id)
        if (state === 'gone' || activeRef.current !== id) return
        connect(id, true)
      }, retryDelay(attemptRef.current++, RECONNECT_MS))
    }
  }, [closeStream, refreshChat, refreshDetail, refreshList, setError, piece, track, buffer])

  const readPace = useCallback(() => ({ ...paceRef.current }), [])

  const select = useCallback(async (id) => {
    // A pending piece belongs to the chat being closed, not the one opened.
    buffer.cancel()
    clearTimeout(lostRef.current)
    lostRef.current = null
    setReconnecting(false)
    activeRef.current = id
    setActiveId(id)
    // The message of a new chat belongs to the chat that is created for it;
    // any other chat that opens leaves it behind.
    setSending(o => (o && o.chatId === null && id ? { ...o, chatId: id } : (o && o.chatId !== id ? null : o)))
    epochRef.current++
    setLive(emptyLive())
    setNotes([])
    track('resync')
    setUsage(null)
    setPausedSteps(0)
    setUsageHistory([])
    setFirstTokenMs(null)
    paceRef.current = { turnAt: 0, firstAt: 0, reqAt: 0, lastAt: 0, reqChunks: 0 }
    setError('')
    setDetail(null)
    setMessages([])
    attemptRef.current = 0
    if (!id) {
      closeStream()
      return
    }
    setLoading(true)
    connect(id)
    await refreshChat(id)
    setLoading(false)
  }, [closeStream, connect, refreshChat, setError, track, buffer])

  useEffect(() => {
    refreshList()
    const seeded = seedRef.current?.id
    if (seeded) {
      activeRef.current = seeded
      connect(seeded)
      refreshChat(seeded).then(() => { if (activeRef.current === seeded) setLoading(false) })
    }
    return () => {
      activeRef.current = null
      clearTimeout(lostRef.current)
      closeStream()
    }
  }, [refreshList, closeStream, connect, refreshChat])

  // switches are the drafted switches of the new chat (useChatSwitches).
  // incognito is the level of an incognito chat ('' for a normal one): the
  // create request carries the marker, and the server keeps the chat in its
  // memory only. It refuses a level it does not offer (403).
  const createChat = useCallback(async (model, agentId, switches, projectId, incognito = '') => {
    setError('')
    if (incognito) setIncognitoMarker(incognito)
    let created
    try {
      created = await chatsApi.create(model, undefined, agentId, false, switches || undefined, incognito ? undefined : (projectId || undefined))
    } catch (e) {
      if (incognito) setIncognitoMarker('')
      throw e
    }
    if (incognito) rememberIncognitoChat(created.id, created.incognito || incognito)
    setMadeHere(created.id)
    await refreshList()
    return created.id
  }, [refreshList, setError])

  // Sends go out one after another, so two messages typed quickly reach the
  // server in the order they were typed and cannot swap on the wire.
  const sendChain = useRef(Promise.resolve())
  // The entry takes the row of the server's copy once the transcript has it:
  // remember which line that is, so the row stays this element for good.
  useEffect(() => {
    if (!sending || sending.seq) return
    const seq = adoptedSeq(sending, messages)
    if (seq) setSending(o => (o && o === sending ? { ...o, seq, status: o.status === 'failed' ? o.status : 'sent' } : o))
  }, [sending, messages])

  // Draws the message of the person now. The first message of a new chat calls
  // it before the chat exists; send() then finds the entry.
  const showSending = useCallback((id, text, attached = []) => {
    const base = messagesRef.current.filter(m => m.role === 'user').length
    const entry = newOptimistic({ chatId: id, text, files: attached, base: id ? base : 0, queued: Boolean(id && queuesRef.current) })
    sendingRef.current = entry
    setSending(entry)
  }, [])

  // The send did not happen: the message leaves the way it came, a short fade,
  // and the caller gives the text back to the box.
  const dropSending = useCallback(() => {
    const entry = sendingRef.current
    if (!entry) return
    sendingRef.current = null
    const still = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches
    if (still) { setSending(o => (o && o.key === entry.key ? null : o)); return }
    setSending(o => (o && o.key === entry.key ? { ...o, status: 'failed' } : o))
    setTimeout(() => setSending(o => (o && o.key === entry.key ? null : o)), RETRACT_MS)
  }, [])

  // command: { skill } or { agent } of a message typed as a slash command.
  // options.typed: the words are what the person typed (see chatsApi.send).
  const send = useCallback((id, text, attached = [], command, options) => {
    setError('')
    // Shown before anything goes out, unless the page showed it already (the
    // first message of a new chat).
    if (!sendingRef.current || sendingRef.current.text !== text) showSending(id, text, attached)
    const entry = sendingRef.current
    setSending(o => (o && o.key === entry.key && !o.chatId ? { ...o, chatId: id } : o))
    const run = async () => {
      try {
        const res = await chatsApi.send(id, text, attached, command, options)
        // Another chat may be open by now: its state is not this chat's.
        if (res.started && activeRef.current === id) setDetail(d => (d ? { ...d, running: true } : d))
        // Only the server knows whether it went to the model or waits.
        setSending(o => (o && o.key === entry.key ? { ...o, queued: !res.started } : o))
        await refreshChat(id)
        // A message that waits for a running turn shows in the waiting list.
        if (sendingRef.current?.key === entry.key) sendingRef.current = null
        setSending(o => (o && o.key === entry.key ? { ...o, status: 'sent' } : o))
        return res
      } catch (e) {
        if (sendingRef.current?.key === entry.key) dropSending()
        throw e
      }
    }
    const result = sendChain.current.then(run, run)
    sendChain.current = result.catch(() => {})
    return result
  }, [refreshChat, setError, showSending, dropSending])

  const act = useCallback(async (id, call) => {
    setError('')
    try {
      await call()
    } catch (e) {
      setError(e.message)
    }
    await refreshDetail(id)
  }, [refreshDetail, setError])

  // The last goes first: with the first of them gone, a turn could take the rest.
  const cancelPending = useCallback((id, pids) => act(id, async () => {
    for (const pid of [pids].flat().reverse()) await chatsApi.cancelPending(id, pid)
  }), [act])
  const stop = useCallback((id) => {
    if (activeRef.current === id) track('stop')
    return act(id, () => chatsApi.stop(id))
  }, [act, track])
  const sendNow = useCallback((id) => act(id, () => chatsApi.sendNow(id)), [act])
  const stopWaiting = useCallback((id) => act(id, () => chatsApi.stopWaiting(id)), [act])

  // A chat in the line of its agent starts by itself, on any server of the
  // cluster. Read it again now and then, so the notice goes away and the turn
  // shows when it starts.
  const waitingId = detail?.waiting && !detail?.waiting.timed_out ? detail.id : ''
  useEffect(() => {
    if (!waitingId) return undefined
    const timer = setInterval(() => refreshChat(waitingId), 3000)
    return () => clearInterval(timer)
  }, [waitingId, refreshChat])

  // The goal. setGoal answers { goal, replaced } so the page can say what a
  // new goal replaced; the others read the chat again. A failure shows like
  // any other.
  const goalCall = useCallback(async (id, call) => {
    setError('')
    try {
      const res = await call()
      await refreshChat(id)
      return res
    } catch (e) {
      if (activeRef.current === id) setError(e.message)
      return null
    }
  }, [refreshChat, setError])
  const setGoal = useCallback((id, text) => goalCall(id, () => chatsApi.setGoal(id, text)), [goalCall])
  const clearGoal = useCallback((id) => goalCall(id, () => chatsApi.clearGoal(id)), [goalCall])
  const resumeGoal = useCallback((id) => goalCall(id, () => chatsApi.resumeGoal(id)), [goalCall])
  const pauseGoal = useCallback((id) => goalCall(id, () => chatsApi.stop(id)), [goalCall])
  // Loops: start answers the new loop (or throws, for the caller to show);
  // the others show their error like any action of the chat.
  const startLoop = useCallback(async (id, interval, prompt) => {
    const loop = await chatLoopsApi.start(id, interval, prompt)
    await refreshDetail(id)
    return loop
  }, [refreshDetail])
  const setLoopState = useCallback((id, loopId, state) => act(id, () => chatLoopsApi.setState(id, loopId, state)), [act])
  const stopLoop = useCallback((id, loopId) => act(id, () => chatLoopsApi.stop(id, loopId)), [act])
  const stopLoops = useCallback((id) => act(id, () => chatLoopsApi.stopAll(id)), [act])
  const stopJob = useCallback((id, jobId) => act(id, () => chatLoopsApi.stopJob(id, jobId)), [act])

  // A title or a model answers 409 while a turn runs; settings apply from the
  // next turn. The caller gets the error to show where the change was made.
  const update = useCallback(async (id, fields) => {
    const out = await chatsApi.update(id, fields)
    if (activeRef.current === id) setDetail(d => (d ? { ...d, ...out } : d))
    await refreshList()
    return out
  }, [refreshList])

  // Moves a chat into a project (or out, with '') and sets the other projects
  // it reads. Both answer the chat and 409 while a turn runs; the error goes
  // to the caller, which shows it by the control.
  const adopt = useCallback(async (id, out) => {
    // The server leaves an empty project_id and pulled_projects out, so a
    // merge alone would keep the old values.
    const next = { ...out, project_id: out?.project_id || '', pulled_projects: out?.pulled_projects || [] }
    if (activeRef.current === id) setDetail(d => (d ? { ...d, ...next } : d))
    // The change is applied; a failed list refresh must not report it as failed.
    try { await refreshList() } catch { /* the list catches up on the next poll */ }
    return next
  }, [refreshList])
  const setProject = useCallback(async (id, projectId) => adopt(id, await chatProjectsApi.setChatProject(id, projectId)), [adopt])
  const setPulled = useCallback(async (id, projectIds) => adopt(id, await chatProjectsApi.setChatPulled(id, projectIds)), [adopt])

  // Renaming answers 409 while a turn runs; the error shows like any other.
  const rename = useCallback(async (id, title) => {
    setError('')
    try {
      await update(id, { title })
    } catch (e) {
      setError(e.message)
      await refreshList()
    }
  }, [update, refreshList, setError])

  // Regenerate and edit cut the transcript and start a new turn: read it again.
  const restart = useCallback(async (id, call) => {
    setError('')
    try {
      const res = await call()
      if (res?.started && activeRef.current === id) {
        setDetail(d => (d ? { ...d, running: true } : d))
        // An auto-resume can start a turn while the stream waits for its next
        // reconnect: open it now, from the last id, so the new turn shows
        // without the backoff wait. An open stream already carries the turn.
        if (!sourceRef.current) connect(id, true)
      }
    } catch (e) {
      if (activeRef.current === id) setError(e.message)
    }
    await refreshChat(id)
  }, [connect, refreshChat, setError])
  const regenerate = useCallback((id) => restart(id, () => chatsApi.regenerate(id)), [restart])

  // Retry of a failed turn: the server goes on from where it stopped and
  // removes nothing. The guard makes a double click one call; the server
  // answers started: false to a second one anyway (another window).
  const [resuming, setResuming] = useState(false)
  const resumingRef = useRef(false)
  const resume = useCallback(async (id) => {
    if (resumingRef.current) return
    resumingRef.current = true
    setResuming(true)
    try {
      await restart(id, () => chatsApi.resume(id))
    } finally {
      resumingRef.current = false
      setResuming(false)
    }
  }, [restart])
  // Why the last turn failed, as the transcript keeps it (a reload has no
  // live event).
  const failureSaved = useMemo(() => savedFailure(messages), [messages])
  const editMessage = useCallback((id, seq, text) => restart(id, () => chatsApi.editMessage(id, seq, text)), [restart])

  // The context commands. They answer 409 while a turn runs; the caller
  // shows the error. The transcript is read again for the marker.
  const compact = useCallback(async (id) => {
    const out = await chatsApi.compact(id)
    if (activeRef.current === id) setUsage(u => (u ? { ...u, used: out.after } : u))
    await refreshChat(id)
    return out
  }, [refreshChat])
  const clear = useCallback(async (id) => {
    await chatsApi.clear(id)
    if (activeRef.current === id) setUsage(u => (u ? { ...u, used: 0 } : u))
    await refreshChat(id)
  }, [refreshChat])

  const remove = useCallback(async (id) => {
    await chatsApi.delete(id)
    if (activeRef.current === id) await select(null)
    await refreshList()
  }, [refreshList, select])

  return {
    chats, persistent, imageModel, incognitoSetting, files, activeId, detail, messages, live, notes, error, failure, failureSaved, resuming, loading, inference, usage, usageHistory, firstTokenMs, readPace, ticks, madeHere, startedTurn, reconnecting, pausedSteps,
    running: Boolean(detail?.running),
    lastTurn: detail?.last_turn || '',
    // The server resumes an interrupted turn by itself (see utils/turnResume.js).
    willResume: Boolean(detail?.will_resume),
    resumeAttempts: detail?.resume_attempts || 0,
    refreshChat,
    pending: detail?.pending || NO_PENDING,
    // Where the chat stands in the line of its agent, null when it is not in line.
    waiting: detail?.waiting || null,
    goal: detail?.goal || null,
    // The loops of the chat, oldest first (pending, active, paused or ended).
    loops: detail?.loops || [],
    // The background jobs of the chat and of its sub-agents.
    jobs: detail?.jobs || [],
    // The command that waits for a yes, as the server keeps it with the chat: a
    // reload shows the card again. Null when none waits.
    hostConsent: detail?.host_consent ? { chatId: detail.id, id: detail.host_consent.id, command: detail.host_consent.command || '', job: !!detail.host_consent.job } : null,
    sending, showSending, dropSending,
    select, createChat, send, cancelPending, stop, sendNow, stopWaiting, startLoop, setLoopState, stopLoop, stopLoops, stopJob, remove, rename, update, setProject, setPulled, regenerate, resume, editMessage, refreshList, compact, clear,
    setGoal, clearGoal, resumeGoal, pauseGoal,
    clearError: () => setError(''),
  }
}
