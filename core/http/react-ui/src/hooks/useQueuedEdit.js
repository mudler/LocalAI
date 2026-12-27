import { useCallback, useEffect, useRef, useState } from 'react'
import { chatsApi } from '../utils/api'
import { refusal } from '../utils/queuedMessages'

// The next try after a hold that did not reach the server.
const RETRY_MS = 5000

// The open edits by chat, so that another page and back does not lose one.
const kept = new Map()

// The edit of a message that waits for the model, one for each chat.
//
// While the editor is open the server holds the message, so the model takes it
// only with the final words. The hold lapses unless this hook renews it, so a
// closed tab does not keep the queue. Leaving the chat ends the hold and keeps
// the words; coming back opens the editor again.
//
// The model can still take the message: the hold came too late, or the page
// slept and the hold lapsed. The words are never lost then: toBox(text) puts
// them in the message box and answers false when the box is not empty, in which
// case the notice carries them.
//
//   edit    { id, text, from, files, saving, error } or null
//   notice  { why: 'taken' | 'removed', text, boxed, files } or null
export function useQueuedEdit({ chatId, loaded, pending, toBox, refresh, onClose }) {
  const [edits, setEdits] = useState(() => Object.fromEntries(kept))
  const [notices, setNotices] = useState({})
  const editsRef = useRef(edits)
  const holdRef = useRef(null)
  const cb = useRef({})
  cb.current = { toBox, refresh, onClose }

  // fn gets the edit of the chat and answers the next one, or null to close it.
  const change = useCallback((chat, fn) => {
    const cur = editsRef.current[chat] || null
    const next = fn(cur)
    if (next === cur) return
    const all = { ...editsRef.current }
    if (next) { all[chat] = next; kept.set(chat, next) } else { delete all[chat]; kept.delete(chat) }
    editsRef.current = all
    setEdits(all)
  }, [])

  const lose = useCallback((chat, id, why) => {
    const e = editsRef.current[chat]
    if (!e || e.id !== id) return
    change(chat, () => null)
    const text = e.text.trim()
    const mine = text && text !== e.from.trim() ? text : ''
    const boxed = mine ? cb.current.toBox(mine) !== false : false
    setNotices(n => ({ ...n, [chat]: { why, text: mine, boxed, files: e.files > 0 } }))
    cb.current.refresh(chat)
  }, [change])

  // Asks for the hold, or renews it. h.ready settles when the last ask did.
  const ask = useCallback((h) => {
    clearTimeout(h.timer)
    const run = async () => {
      let wait = RETRY_MS
      try {
        const first = !h.hold
        const res = await chatsApi.holdPending(h.chat, h.id, h.hold)
        h.hold = res.hold
        wait = (res.expires_in * 1000) / 3
        if (h.over) return
        change(h.chat, (e) => {
          if (!e || e.id !== h.id) return e
          // Another window changed the words before this one held them.
          const now = res.message?.text ?? e.from
          const fresh = first && now !== e.from && e.text === e.from
          return { ...e, error: e.error === 'elsewhere' ? '' : e.error, ...(fresh ? { text: now, from: now } : {}) }
        })
      } catch (err) {
        if (h.over) return
        const why = refusal(err)
        if (why === 'taken' || why === 'removed') { h.over = true; lose(h.chat, h.id, why); return }
        if (why === 'elsewhere') {
          h.hold = ''
          change(h.chat, e => (e && e.id === h.id ? { ...e, error: 'elsewhere' } : e))
        }
      }
      h.timer = setTimeout(() => ask(h), wait)
    }
    h.ready = run()
    return h.ready
  }, [change, lose])

  const edit = (chatId && edits[chatId]) || null
  const editId = edit?.id || ''
  useEffect(() => {
    if (!chatId || !editId) return undefined
    const h = { chat: chatId, id: editId, hold: '', timer: 0, over: false, ready: null }
    holdRef.current = h
    ask(h)
    const leave = () => { if (h.hold) chatsApi.releasePending(h.chat, h.id, h.hold, { keepalive: true }).catch(() => {}) }
    window.addEventListener('pagehide', leave)
    return () => {
      window.removeEventListener('pagehide', leave)
      h.over = true
      clearTimeout(h.timer)
      // An ask on its way may still give a hold: release what it gives.
      h.ready.then(leave)
    }
  }, [chatId, editId, ask])

  // The message left the queue: ask what became of it.
  const gone = !!editId && loaded && !pending.some(p => p.id === editId)
  useEffect(() => {
    const h = holdRef.current
    if (gone && h && !h.over && !editsRef.current[h.chat]?.saving) h.ready.then(() => { if (!h.over) ask(h) })
  }, [gone, ask])

  // Opens the editor. One with changes stays open: its words are not dropped
  // for another message.
  const open = useCallback((p) => {
    if (!chatId) return
    setNotices(n => (n[chatId] ? { ...n, [chatId]: null } : n))
    change(chatId, e => (e && (e.id === p.id || e.text !== e.from) ? e : { id: p.id, text: p.text || '', from: p.text || '', files: p.attachments?.length || 0, saving: false, error: '' }))
  }, [chatId, change])

  const setText = useCallback((text) => change(chatId, e => (e ? { ...e, text } : e)), [chatId, change])

  const discard = useCallback(() => {
    change(chatId, () => null)
    cb.current.onClose()
  }, [chatId, change])

  // Answers whether nothing is left to save.
  const save = useCallback(async () => {
    const e = editsRef.current[chatId]
    const h = holdRef.current
    if (!e) return true
    const text = e.text.trim()
    if (!text || e.saving) return false
    if (text === e.from.trim()) {
      change(chatId, () => null)
      await h.ready.then(() => {}) // the release that follows needs the hold
      cb.current.onClose()
      return true
    }
    const mark = (fields) => change(h.chat, x => (x && x.id === e.id ? { ...x, ...fields } : x))
    mark({ saving: true, error: '' })
    await h.ready
    clearTimeout(h.timer)
    if (h.over) { mark({ saving: false }); return false }
    try {
      await chatsApi.editPending(h.chat, h.id, text, h.hold)
      h.hold = '' // the change ended it
      change(h.chat, x => (x && x.id === e.id ? null : x))
      cb.current.onClose()
      await cb.current.refresh(h.chat)
      return true
    } catch (err) {
      const why = refusal(err)
      if (why === 'taken' || why === 'removed') { h.over = true; lose(h.chat, h.id, why); return false }
      mark({ saving: false, error: why || err.message || 'network' })
      if (!h.over) h.timer = setTimeout(() => ask(h), RETRY_MS)
      return false
    }
  }, [chatId, change, lose, ask])

  const dismiss = useCallback(() => setNotices(n => ({ ...n, [chatId]: null })), [chatId])

  return { edit, notice: (chatId && notices[chatId]) || null, open, setText, save, discard, dismiss }
}
