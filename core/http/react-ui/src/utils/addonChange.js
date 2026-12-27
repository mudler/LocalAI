// What the chat shows under the tool entry of an add-on change. The server writes
// the entry as "name: summary" on the first line and the host's result document
// after it (capped, so a long one may not parse: then nothing extra is shown).
// A change tool of an enabled add-on is applied at once; the person's switch for
// the add-on is the consent, so there is no Confirm or Cancel. The safety net is
// undo: when the add-on kept a change set, the card has an Undo button. Only the
// fields the host sets decide what is drawn; the arguments of the call (a
// command) are shown as text only.

import { CONFIRMED_SUMMARY, toolArg, toolVerb } from './toolLabels.js'
import { validProposalId } from '../addons/slots.js'

const NAME = /^addon__([a-z][a-z0-9-]{0,63})__([a-z][a-z0-9-]{0,63})$/
// The shapes the host uses: an operation ID and a resource ID. A button is drawn
// only for IDs of these shapes, so an ID never reaches a URL as anything else.
const CHANGE_ID = /^[a-z][a-z0-9-]{0,63}$/
const RESOURCE_ID = /^[a-z][a-z0-9-]{0,63}$/

function document(text) {
  if (typeof text !== 'string') return null
  const nl = text.indexOf('\n')
  if (nl < 0) return null
  try {
    const v = JSON.parse(text.slice(nl + 1))
    return v && typeof v === 'object' ? v : null
  } catch {
    return null
  }
}

const str = (v) => (typeof v === 'string' ? v : '')

// A file the add-on published to the chat: { id, name, mediaType, size, preview,
// previewTruncated }. Only the host's path shape is read, so an ID never
// reaches a URL as anything else. size is -1 when the host did not say.
const OUTPUT_PATH = /^\/workspace\/output\/([0-9a-f]{32})\/([a-zA-Z0-9][a-zA-Z0-9._-]{0,47})$/
function outputFiles(files) {
  if (!Array.isArray(files)) return []
  return files.flatMap(f => {
    const match = typeof f?.path === 'string' && OUTPUT_PATH.exec(f.path)
    if (!match || match[2] !== f.name) return []
    return [{
      id: match[1],
      name: match[2],
      ...(str(f.mediaType) && { mediaType: f.mediaType }),
      size: Number.isFinite(f.savedBytes) && f.savedBytes >= 0 ? f.savedBytes : -1,
      preview: str(f.preview),
      previewTruncated: f.previewTruncated === true,
    }]
  })
}

// The name of the connection a call used. The host writes it as "as Work" or
// "as Work, repository acme/widgets"; the name is the part before the comma.
function connectionName(line) {
  const m = /^as (.+?)(?:, |$)/.exec(str(line))
  return m ? m[1].slice(0, 80) : ''
}

// { kind: 'applied', id, addonId, tool, summary, action, count, undoable,
// changeId, resourceId, undo, reason, connection, exitCode, files } for a change
// made at once, { kind: 'proposed', id, addonId, tool, summary, proposalId } for
// one that is left waiting (its connection asks first), or null for any other
// entry. proposalId is set only for an ID of the host's proposal shape, so the
// card can open the approval of exactly that proposal.
// undoable is true only with a change ID and a resource ID that can be sent;
// reason says why a change cannot be undone, when the add-on said so. id is the
// operation; files and exitCode are set for a tool that publishes its output
// to the chat (exitCode is null when the add-on gave none).
export function addonChange(text) {
  const first = typeof text === 'string' ? text.split('\n')[0] : ''
  const at = first.indexOf(':')
  const m = NAME.exec(at < 0 ? first : first.slice(0, at))
  if (!m) return null
  const summary = at < 0 ? '' : first.slice(at + 1).trim()
  const doc = document(text)
  if (!doc) return null
  if (doc.kind === 'applied' && doc.applied && typeof doc.applied === 'object') {
    const a = doc.applied
    const changeId = str(a.changeId)
    const resourceId = str(a.resourceId)
    const undoable = a.undoable === true && CHANGE_ID.test(changeId) && RESOURCE_ID.test(resourceId)
    const outputs = a.chatOutputs === true && a.result && typeof a.result === 'object' ? a.result : null
    const exit = outputs?.status?.exitCode
    return {
      kind: 'applied',
      id: str(a.id).slice(0, 128),
      addonId: m[1],
      tool: m[2],
      summary,
      action: typeof a.action === 'string' ? a.action : '',
      count: Number.isFinite(a.count) ? a.count : 0,
      undoable,
      changeId: undoable ? changeId : '',
      resourceId: undoable ? resourceId : '',
      undo: undoable ? str(a.undo) : '',
      reason: undoable ? '' : str(a.reason).replace(/^cannot be undone:\s*/i, ''),
      connection: connectionName(doc.connection),
      exitCode: Number.isInteger(exit) ? exit : null,
      files: outputs ? outputFiles(outputs.files) : [],
    }
  }
  if (doc.kind === 'proposal') {
    const proposalId = doc.proposal?.id
    return {
      kind: 'proposed', id: str(proposalId).slice(0, 128), addonId: m[1], tool: m[2], summary,
      proposalId: validProposalId(proposalId) ? proposalId : '',
    }
  }
  return null
}

// The reason the host gives when the add-on kept no change set and said
// nothing more (noUndoReason in core/services/addons/tools/adapter.go). The
// card says it in words that fit the calls instead of repeating it.
export const NO_CHANGE_SET = 'the add-on keeps no change set for it'

// The summary a confirmed result is stored with (see RecordOutputResult): it
// carries no arguments, so the call keeps the words of the entry it confirms.
const CONFIRMED = CONFIRMED_SUMMARY

// The add-on changes of a run of tool lines, one group per add-on in the order
// the add-ons first acted. entries: [{ text, duration }] (duration in ms, or
// null when not known). Each group:
//   addonId, run (every call is a command), calls, files, connection,
//   undoable (how many calls can be undone), waiting, failed,
//   reasons (the distinct reasons why a call cannot be undone; '' when the
//   add-on said none), total (ms, null unless every call's time is known)
// A call is one operation: the same operation stored twice (a held change and
// its confirmed result, or a result stored again) is drawn once, as its
// latest state. A file is drawn once, under the first call that has it.
export function groupAddonChanges(entries, settled = null) {
  const groups = new Map()
  for (const { text, duration = null } of entries || []) {
    let c = addonChange(text)
    if (!c) continue
    // A held change confirmed later in the chat (settledChanges) is drawn as
    // that result, with the words of the call it confirms.
    const later = c.kind === 'proposed' && c.id && settled ? settled.get(c.id) : null
    if (later) c = { ...later, summary: c.summary }
    let g = groups.get(c.addonId)
    if (!g) {
      g = { addonId: c.addonId, calls: [], byId: new Map() }
      groups.set(c.addonId, g)
    }
    const prev = c.id ? g.byId.get(c.id) : null
    if (prev) {
      const keep = c.kind === 'proposed' && prev.change.kind === 'applied'
      if (!keep) {
        const summary = c.summary === CONFIRMED || !c.summary ? prev.change.summary : c.summary
        prev.change = { ...c, summary }
        if (duration !== null) prev.duration = duration
      }
      continue
    }
    const call = { key: c.id || `n${g.calls.length}`, change: c, duration }
    g.calls.push(call)
    if (c.id) g.byId.set(c.id, call)
  }
  return [...groups.values()].map(({ addonId, calls }) => {
    const seen = new Set()
    const out = calls.map(({ key, change, duration }) => {
      const files = (change.files || []).filter(f => !seen.has(f.id) && seen.add(f.id))
      const arg = change.summary === CONFIRMED ? '' : toolArg(change.summary)
      // Only a command that ran and said so failed: a change that waits has no
      // exit code at all.
      return { key, change, duration, arg, files, failed: Number.isInteger(change.exitCode) && change.exitCode !== 0 }
    })
    const applied = out.filter(x => x.change.kind === 'applied')
    const notUndoable = applied.filter(x => !x.change.undoable)
    const durations = out.map(x => x.duration)
    return {
      addonId,
      calls: out,
      run: out.every(x => toolVerb(x.change.tool) === 'run'),
      files: out.reduce((n, x) => n + x.files.length, 0),
      connection: applied.map(x => x.change.connection).find(Boolean) || '',
      undoable: applied.length - notUndoable.length,
      notUndoable: notUndoable.length,
      waiting: out.length - applied.length,
      failed: out.filter(x => x.failed).length,
      reasons: [...new Set(notUndoable.map(x => x.change.reason))],
      total: durations.length > 0 && durations.every(d => Number.isFinite(d)) ? durations.reduce((a, d) => a + d, 0) : null,
    }
  })
}

// The typed refusals of the add-on tools that the chat explains in plain words.
// invalid_request is listed only when the add-on said why (message).
export const REFUSAL_CODES = ['not_permitted', 'resource_unreachable', 'not_running', 'invalid_request']

// { code, addonId, message } for a tool entry whose result is a typed refusal
// ({"kind":"error","code":...}), or null. message is the add-on's own short
// reason, when it gave one; it is shown as text, never as markup.
export function toolRefusal(text) {
  const doc = document(text)
  if (!doc || doc.kind !== 'error' || !REFUSAL_CODES.includes(doc.code)) return null
  const message = str(doc.message).slice(0, 300)
  if (doc.code === 'invalid_request' && !message) return null
  const first = typeof text === 'string' ? text.split('\n')[0] : ''
  const m = NAME.exec(first.split(':')[0] || '')
  return { code: doc.code, addonId: m ? m[1] : '', message }
}

// Only call with files validated by addonChange; the chat is the current view.
export function outputDownloadPath(chatId, file) {
  return `/api/chats/${encodeURIComponent(chatId)}/output/${file.id}/${encodeURIComponent(file.name)}`
}

// The held changes of a chat that were confirmed later, by operation ID: the
// "confirmed" entries the host notes in the chat (see RecordOutputResult). texts
// are the tool lines of the whole chat.
export function settledChanges(texts) {
  const out = new Map()
  for (const text of texts || []) {
    const c = addonChange(text)
    if (c && c.kind === 'applied' && c.id && c.summary === CONFIRMED) out.set(c.id, c)
  }
  return out
}
