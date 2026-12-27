// The messages that wait for the model, as the end of the thread shows them.
// The words are in chats.json under pending.*.

// So many messages show one by one; with more, the older ones fold.
export const QUEUE_SHOWN = 4
const NEWEST = 2

// What the group waits for. Answers { kind, send }: kind picks the words, and
// send says that only the person starts the messages (Send now).
//
//   wait     where the chat stands in the line of its agent (ChatsAgentWait)
//   editing  this page edits one of them
//   resumes  the server goes on with the interrupted turn by itself
//   loading  the model of the running turn is not up yet
export function queueState({ pending = [], editing = false, running = false, wait = null, lastTurn = '', resumes = false, loading = false } = {}) {
  if (wait && !wait.timed_out) return { kind: 'line', send: false }
  const held = editing || pending.some(p => p.held)
  if (running) return { kind: held ? 'held' : loading ? 'loading' : 'next', send: false }
  if (held && pending.some(p => p.starts_after_edit)) return { kind: 'held', send: false }
  if (wait) return { kind: 'lapsed', send: true }
  if (lastTurn === 'interrupted' && resumes) return { kind: 'next', send: false }
  if (lastTurn === 'stopped') return { kind: 'stopped', send: true }
  if (lastTurn === 'failed' || lastTurn === 'interrupted') return { kind: 'failed', send: true }
  return { kind: 'idle', send: true }
}

// Splits the messages into the ones behind the fold and the ones that show.
export function foldQueue(pending) {
  if (pending.length <= QUEUE_SHOWN) return { early: [], shown: pending }
  return { early: pending.slice(0, -NEWEST), shown: pending.slice(-NEWEST) }
}

// Why the server refused to hold or change a message: 'taken' (the model has
// it), 'removed', 'elsewhere' (another window edits it) or '' for anything else.
export function refusal(e) {
  if (e?.status === 404) return 'removed'
  if (e?.status === 409) return e.type === 'message_held' ? 'elsewhere' : 'taken'
  return ''
}

// The lines of the transcript that were waiting a moment ago: they keep their
// place and turn solid in place of arriving like a new message. before and
// after are { messages, pending } of the same chat. Messages that start a turn
// together are one line, which begins with the first of them.
export function takenLines(before, after) {
  const still = new Set(after.pending.map(p => p.id))
  const gone = before.pending.filter(p => !still.has(p.id))
  if (gone.length === 0) return []
  const known = new Set(before.messages.map(m => m.seq))
  const texts = new Set(gone.map(p => (p.text || '').trim()))
  const first = (gone[0].text || '').trim()
  return after.messages
    .filter(m => m.role === 'user' && m.seq && !known.has(m.seq))
    .filter(m => { const x = (m.text || '').trim(); return texts.has(x) || (first && x.startsWith(`${first}\n\n`)) })
    .map(m => m.seq)
}
