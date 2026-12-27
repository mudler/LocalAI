import { useState } from 'react'
import { takenLines } from '../utils/queuedMessages'

const NONE = Object.freeze([])

// The seqs of the transcript lines that were in the queue until the last read
// of the chat (see takenLines). The transcript and the queue change in one
// step, so the comparison runs during the render that shows them.
export function useTakenLines(chatId, messages, pending) {
  const [seen, setSeen] = useState({ chatId, messages, pending, taken: NONE })
  if (seen.chatId === chatId && seen.messages === messages && seen.pending === pending) return seen.taken
  const now = seen.chatId === chatId ? takenLines(seen, { messages, pending }) : NONE
  const taken = now.length ? now : (seen.chatId === chatId ? seen.taken : NONE)
  setSeen({ chatId, messages, pending, taken })
  return taken
}
