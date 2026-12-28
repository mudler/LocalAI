import { useCallback, useEffect, useRef, useState } from 'react'
import { chatNotificationsApi, chatsApi } from '../utils/api'
import { menuChats } from '../utils/chatThread'
import { orderRecentChats } from '../utils/groupRecentChats'
import { needsYouIds } from '../utils/originChats'
import { pendingChatDeletes, useChatDeleted } from './useChatDelete'
import { usePolling } from './usePolling'

// How often the sidebar asks again while a chat it lists is still running. A
// turn that ends while another chat is open (or the page is elsewhere) sends no
// event to the sidebar, so only a new read clears the busy mark.
export const RUNNING_POLL_MS = 4000

const EVENT = 'localai:chats-list'

// The pages that hold the whole chat list (a transcript, All chats) announce
// it after a change (a new chat, a rename, a delete, an Undo), with the rows
// they hide while an undo is offered already left out. The sidebar follows
// the announcement instead of asking the server again.
export function announceChats(chats) {
  window.dispatchEvent(new CustomEvent(EVENT, { detail: chats }))
}

// Running chats first, then the most recently active (see orderRecentChats).
export function newestChats(chats, limit) {
  return orderRecentChats(chats).slice(0, limit)
}

// The newest chats of the signed-in user, for the sidebar. Only the chats a
// person started: the ones a trigger, a connector or a page started have their
// own area (All chats, second tab). It reads
// GET /api/chats?limit=N&kind=chat&origin=person when it starts and whenever `key` changes
// (the sidebar passes the route), and takes the announcements in between.
// With pins it uses the same history window as All chats so a pin stays
// visible when its chat drops out of Recent.
// A failed read keeps what is shown: the list is a shortcut, not a record.
export function useRecentChats(enabled, limit, key, pins) {
  const [chats, setChats] = useState([])
  const read = useRef(0)
  const fetchLimit = pins.length ? 200 : limit

  const reload = useCallback(async () => {
    const request = ++read.current
    try {
      const r = await chatsApi.list(fetchLimit, 'chat', 'person')
      if (read.current === request) {
        setChats(menuChats((r?.conversations || []).filter(c => c.kind !== 'subagent')).filter(c => !c.origin))
      }
    } catch { /* keeps what is shown; the next tick asks again */ }
  }, [fetchLimit])

  useEffect(() => {
    if (!enabled) { setChats([]); return undefined }
    reload()
    return () => { read.current++ }
  }, [enabled, key, reload])

  useChatDeleted((id) => {
    if (!enabled) return
    setChats(previous => previous.filter(c => c.id !== id))
    reload()
  })

  // While a listed chat runs, read the list again until none does: its turn
  // can end with no other event reaching the sidebar.
  const available = chats.filter(c => !pendingChatDeletes.has(c.id))
  const byId = new Map(available.map(c => [c.id, c]))
  const pinned = pins.map(id => byId.get(id)).filter(Boolean)
  const recent = newestChats(available.filter(c => !pins.includes(c.id)), limit)
  const anyRunning = [...pinned, ...recent].some(c => c.running)
  usePolling(reload, RUNNING_POLL_MS, { enabled: enabled && anyRunning, immediate: false })

  useEffect(() => {
    if (!enabled) return undefined
    const onList = (e) => setChats((e.detail || []).filter(c => !c.origin))
    window.addEventListener(EVENT, onList)
    return () => window.removeEventListener(EVENT, onList)
  }, [enabled])

  return { pinned, recent }
}

// The chats that a trigger, a connector, a job or a page started, and what
// needs the person among them, for the badge on the sidebar's All chats entry.
// It reads GET /api/chats?kind=chat&origin=automated (and the unread inbox
// items, which say which chats ask for the person) when it starts and whenever
// `key` changes (the sidebar passes the route) and when the tab gets focus
// back. A failed read keeps what is shown.
export function useAutomatedChats(enabled, key) {
  const [state, setState] = useState({ chats: [], needsYou: new Set() })

  const reloadRef = useRef(null)
  // While an automated chat runs, read again until none does (see useRecentChats).
  const anyRunning = state.chats.some(c => c.running)
  usePolling(() => reloadRef.current?.(), RUNNING_POLL_MS, { enabled: enabled && anyRunning, immediate: false })

  useEffect(() => {
    if (!enabled) return undefined
    let live = true
    const load = () => {
      return Promise.all([
        chatsApi.list(200, 'chat', 'automated'),
        chatNotificationsApi.list(true, 200).catch(() => null),
      ]).then(([r, inbox]) => {
        if (!live) return
        setState({
          chats: menuChats((r?.conversations || []).filter(c => c.kind !== 'subagent' && c.origin)),
          needsYou: needsYouIds(inbox?.notifications),
        })
      }).catch(() => {})
    }
    reloadRef.current = load
    load()
    const onVisible = () => { if (document.visibilityState === 'visible') load() }
    document.addEventListener('visibilitychange', onVisible)
    return () => { live = false; reloadRef.current = null; document.removeEventListener('visibilitychange', onVisible) }
  }, [enabled, key])

  return state
}
