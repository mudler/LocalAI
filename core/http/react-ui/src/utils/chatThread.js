// The thread of the chat page, built from the transcript the server keeps and
// the live turn (see chatLive.js). The page draws the rows in one list:
//
//   msg       a message of the person or the model; a model message carries
//             the reasoning and tool lines that came just before it
//   activity  reasoning and tool lines that no model message follows yet
//   app       a tool call that has an MCP App, on a row of its own
//   marker    where the person compacted (marker 'compacted', with before
//             and after) or cleared (marker 'cleared') the model's context
//   goal      a goal line: the goal changed, or the chat went on with it
//   thread    the earlier messages of a messaging thread, before the message
//             that addressed the bot (connector chats only)
//   addon     a message an add-on posted into the chat
//   hostnote  something the host did on its own about a connector message
//
// A tool call with an app keeps the key chatLive gives it (tool-<seq>) in the
// transcript and in the live turn, so its frame is not reloaded when the turn
// ends and the transcript takes the call over.

import { conversationItems, NO_LIVE, toolKey, liveSteps } from './chatLive.js'
import { messageParts } from './chatAttachments.js'
import { fileSize } from './fileInfo.js'
import { PROPOSAL_CARD, CHANGE_CARD } from './chatProposal.js'
import { CHANGE_PROPOSAL_CARD } from './changeProposal.js'

const isActivity = (role) => role === 'reasoning' || role === 'tool'

// Rows of the transcript and of the live turn's apps. The live reasoning, the
// running tool calls and the live text are not rows: the page shows them in the
// one streaming turn at the end (see streamingParts). opts.streaming says that
// a turn is on screen live, for a caller that passes the transcript alone
// (NO_LIVE) so that its rows do not change with every streamed piece.
export function threadRows(messages, live, opts = {}) {
  const rows = []
  let buf = []
  const items = conversationItems(messages || [], live)
  // A message of the model that a call follows in the same turn is what the
  // model said before the call, not the answer: it goes into the activity, in
  // its place, as a note. The answer is the text after the last call.
  // A turn that stopped after a call (it failed or was interrupted) has no
  // answer: its fold would hide all that the model wrote, so its messages stay
  // messages. The last turn's answer can still be on its way in the live turn.
  const note = new Set()
  const streaming = opts.streaming ?? liveBusy(live)
  let calls = false
  let answered = streaming
  for (let i = items.length - 1; i >= 0; i--) {
    const m = items[i].type === 'message' ? items[i].m : null
    if (!m) continue
    if (m.role === 'tool') calls = true
    else if (m.role === 'assistant') {
      if (!m.text?.trim()) continue
      if (!calls) answered = true
      else if (answered) note.add(m)
    } else if (!isActivity(m.role) && m.role !== 'checkpoint' && m.role !== 'failure') {
      calls = false
      answered = false
    }
  }
  const flush = (key) => {
    if (buf.length > 0) rows.push({ kind: 'activity', key: `a-${key}`, items: buf })
    buf = []
  }
  for (const item of items) {
    if (item.type === 'app') {
      flush(item.key)
      rows.push({ kind: 'app', key: item.key, live: true, tool: item.tool })
      continue
    }
    if (item.type !== 'message') continue
    const m = item.m
    if (m.role === 'tool' && m.app) {
      flush(item.key)
      rows.push({ kind: 'app', key: toolKey(m.seq), live: false, m })
      continue
    }
    if (isActivity(m.role)) {
      buf.push(m)
      continue
    }
    if (m.role === 'assistant' && note.has(m)) {
      buf.push({ ...m, role: 'note' })
      continue
    }
    if (m.role === 'assistant') {
      rows.push({ kind: 'msg', key: `m-${m.seq}`, msg: m, activity: buf.length > 0 ? buf : null })
      buf = []
      continue
    }
    if (m.role === 'compacted' || m.role === 'cleared') {
      flush(m.seq)
      rows.push({ kind: 'marker', key: `k-${m.seq}`, marker: m.role, before: m.before || 0, after: m.after || 0 })
      continue
    }
    if (m.role === 'goal') {
      flush(m.seq)
      rows.push({ kind: 'goal', key: `g-${m.seq}`, msg: m })
      continue
    }
    // Lines only a connector chat has, for the owner's eyes: the earlier
    // messages of the thread that the model read, and what the host did on its
    // own about a message. The model never gets either.
    // A message an add-on posted: its own row, never part of the answer.
    if (m.role === 'addon') {
      flush(m.seq)
      rows.push({ kind: 'addon', key: `ad-${m.seq}`, msg: m })
      continue
    }
    if (m.role === 'thread' || m.role === 'hostnote') {
      flush(m.seq)
      rows.push({ kind: m.role, key: `${m.role === 'thread' ? 'th' : 'hn'}-${m.seq}`, msg: m })
      continue
    }
    if (m.role === 'user') {
      flush(m.seq)
      // A message handed over from Home keeps its row when the server's copy
      // replaces it (composerHandoff.withHandoff).
      rows.push({ kind: 'msg', key: m.rowKey || `m-${m.seq}`, msg: m, activity: null })
    }
    // checkpoints are for the sandbox's undo, not for reading
  }
  flush('end')
  return rows
}

// Whether the live turn has anything on screen yet.
export function liveBusy(live) {
  return Boolean(live && (live.text || live.reasoning || live.tools?.length || live.beats?.length))
}

// The app rows the live turn adds (same shape `threadRows` pushes for `item.type === 'app'`).
// Reuses `conversationItems` so the existing selection rules stay in one place.
export function liveAppRows(messages, live) {
  return conversationItems(messages || [], live || NO_LIVE)
    .filter((item) => item.type === 'app')
    .map((item) => ({ kind: 'app', key: item.key, live: true, tool: item.tool }))
}

const PROPOSAL_KINDS = new Set([PROPOSAL_CARD, CHANGE_CARD, CHANGE_PROPOSAL_CARD])
const isProposalLine = (m) => m.role === 'tool' && PROPOSAL_KINDS.has(m.card?.kind) && Boolean(m.card.id)

// Where the cards of proposals go. A card waits for the person, so it comes
// after the words that explain it: the end of the turn, not where the tool ran.
// A turn is everything after a message of the person (or a marker) up to the
// next one, and it can hold several model messages and tool runs. The tool
// lines and their results keep their place; only the cards move.
//
// Each row gets a field `proposals`: the tool lines whose cards that row draws,
// in the order they happened. It is [] on a row that draws none. The cards of a
// turn go on its last model message; a turn with no model message yet, or a
// turn that is still streaming, gets a row of its own (kind 'proposals') at the
// end, which the page draws after the streaming turn, so the card is appended
// below the text and does not jump when the text grows.
export function placeProposals(rows, { streaming = false } = {}) {
  const out = []
  let turn = []
  const close = (isLast) => {
    const lines = turn.flatMap((r) => (r.kind === 'activity' ? r.items : r.activity || [])).filter(isProposalLine)
    if (turn.length > 0 || lines.length > 0) {
      let carrier = -1
      if (!(isLast && streaming)) {
        for (let i = turn.length - 1; i >= 0; i--) {
          if (turn[i].kind === 'msg' && turn[i].msg.role === 'assistant') { carrier = i; break }
        }
      }
      turn.forEach((r, i) => {
        if (r.kind === 'activity' || r.kind === 'msg') out.push({ ...r, proposals: i === carrier ? lines : [] })
        else out.push(r)
      })
      if (lines.length > 0 && carrier < 0) {
        out.push({ kind: 'proposals', key: `p-${isLast ? 'end' : turn.length}-${lines[0].seq ?? lines[0].card.id}`, items: lines })
      }
    }
    turn = []
  }
  for (const r of rows) {
    if ((r.kind === 'msg' && r.msg.role === 'user') || r.kind === 'marker') {
      close(false)
      out.push(r)
    } else turn.push(r)
  }
  close(true)
  return out
}

// What the streaming turn shows: the reasoning and text of the open round, the
// tool calls of the turn that have no app (an app is a row, see threadRows) and
// the steps in order (liveSteps). A call
// is a tool_call while it runs and a tool_result once it ended.
export function streamingParts(live) {
  const tools = (live?.tools || [])
    .filter((tool) => !tool.appRef)
    .map((tool) => ({
      type: tool.state === 'running' ? 'tool_call' : 'tool_result',
      name: tool.name,
      summary: tool.summary || '',
      result: tool.output || '',
      failed: tool.state === 'failed',
      consent: tool.consent,
    }))
  return { reasoning: live?.reasoning || '', text: live?.text || '', tools, steps: liveSteps(live).steps }
}

// The name and the rest of the first line of a tool entry ("name: summary").
export function toolLine(text) {
  const first = String(text || '').split('\n')[0]
  const at = first.indexOf(':')
  if (at < 0) return { name: first.trim(), summary: '' }
  return { name: first.slice(0, at).trim(), summary: first.slice(at + 1).trim() }
}

// What the transcript stored after the first line of a tool entry.
export function toolOutput(text) {
  const s = String(text || '')
  const nl = s.indexOf('\n')
  return nl < 0 ? '' : s.slice(nl + 1)
}

// The text of the last message the person sent, for the composer's Up key.
export function lastUserText(messages) {
  for (let i = (messages || []).length - 1; i >= 0; i--) {
    if (messages[i].role === 'user') return messageParts(messages[i]).text
  }
  return ''
}

// A message of the person as Markdown: the words, then the names of the
// files it carried (never their paths).
function userMarkdown(m) {
  const { text, attachments } = messageParts(m)
  const parts = []
  if (text) parts.push(text)
  if (attachments.length > 0) {
    parts.push(`Attached: ${attachments.map(a => (a.size > 0 ? `${a.name} (${fileSize(a.size)})` : a.name)).join(', ')}`)
  }
  return parts.join('\n\n')
}

// The command a message was sent with, as one line.
function invokedMarkdown(m) {
  if (!m.invoked?.name) return ''
  const label = { agent: 'Agent', command: 'Command' }[m.invoked.kind] || 'Skill'
  return `_${label}: ${m.invoked.name}_\n\n`
}

// The chat as Markdown: its title, model and date, then every message. Tool
// lines show their first line only.
export function chatMarkdown(chat, messages) {
  const created = chat?.created ? new Date(chat.created) : null
  let md = `# ${chat?.title || 'Chat'}\n\n`
  md += `Model: ${chat?.model || 'Unknown'}\n`
  if (created && !Number.isNaN(created.getTime())) md += `Date: ${created.toLocaleString()}\n`
  md += '\n---\n\n'
  for (const m of messages || []) {
    if (m.role === 'user') md += `## User\n\n${invokedMarkdown(m)}${userMarkdown(m)}\n\n`
    else if (m.role === 'cleared') md += '---\n\n_Context cleared._\n\n'
    else if (m.role === 'compacted') md += `_Context compacted: ${m.before || 0} to ${m.after || 0} tokens._\n\n`
    else if (m.role === 'assistant') md += `## Assistant\n\n${m.text || ''}\n\n`
    else if (m.role === 'reasoning') md += `<details><summary>Thinking</summary>\n\n${m.text || ''}\n\n</details>\n\n`
    else if (m.role === 'tool') md += `> Tool: ${String(m.text || '').split('\n')[0]}\n\n`
  }
  return md
}

// A file name for the Markdown export of a chat.
export function markdownFileName(title) {
  return `${String(title || 'chat').replace(/[^a-zA-Z0-9]/g, '_')}.md`
}

// The chats of the server in the shape the conversations menu reads.
export function menuChats(conversations) {
  return (conversations || []).map((c) => ({
    id: c.id,
    name: c.title || '',
    model: c.model || '',
    running: Boolean(c.running),
    origin: c.origin || '',
    originId: c.origin_id || '',
    originAddon: c.origin_addon || '',
    lastTurn: c.last_turn || '',
    agentId: c.agent_id || '',
    projectId: c.project_id || '',
    assistant: Boolean(c.assistant),
    createdAt: Date.parse(c.created) || 0,
    updatedAt: Date.parse(c.updated) || Date.parse(c.created) || 0,
  }))
}

// The server writes the export file and names it; the link downloads it.
export function downloadFrom(url) {
  const a = document.createElement('a')
  a.href = url
  a.download = ''
  a.click()
}

// The chat of an export file (GET /api/chats/<id>/export?format=json), or
// null when the text is not one. The file holds { chat } or the chat itself.
export function chatFromExport(text) {
  let data
  try { data = JSON.parse(text) } catch { return null }
  const exported = data && typeof data === 'object' && data.chat ? data.chat : data
  return exported && Array.isArray(exported.messages) ? exported : null
}
