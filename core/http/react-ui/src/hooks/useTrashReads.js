import { useCallback, useEffect, useRef, useState } from 'react'
import { filesApi } from '../utils/api'
import { useWorkspaceFeed } from './useWorkspaceFeed'

const initialPage = { entries: [], next: null, loaded: false, loading: true, error: null }

// The badge lives with the workspace session. A page lives only while browsing
// Trash. Never make a folder read (or a count) wait for a page of entries.
export function useTrashReads(tab) {
  const [count, setCount] = useState(null)
  const [page, setPage] = useState(initialPage)
  const countRequest = useRef(null)
  const pageRequest = useRef(null)
  const enabled = Boolean(tab)
  const mounted = useRef(false)
  const open = useRef(false)
  open.current = tab === 'trash'

  const loadCount = useCallback(async () => {
    if (!mounted.current) return
    const request = Symbol()
    countRequest.current = request
    try {
      const { count } = await filesApi.trashCount()
      if (request === countRequest.current) setCount(Number.isInteger(count) && count >= 0 ? count : null)
    } catch {
      if (request === countRequest.current) setCount(null)
    }
  }, [])

  const loadPage = useCallback(async (before = null) => {
    if (!mounted.current || !open.current) return
    const request = Symbol()
    pageRequest.current = request
    setPage(p => ({ ...p, loading: true, error: null }))
    try {
      const { entries, next_cursor: next } = await filesApi.trashEntries(before)
      if (request !== pageRequest.current || !open.current) return
      setPage(p => ({ entries: before == null ? entries : [...p.entries, ...entries], next, loaded: true, loading: false, error: null }))
    } catch (error) {
      if (request === pageRequest.current && open.current) setPage(p => ({ ...p, loading: false, error, retryBefore: before }))
    }
  }, [])

  useEffect(() => {
    if (!enabled) return // ProjectFiles uses the folder hook without a Trash tab.
    mounted.current = true
    // StrictMode's discarded mount must not start a second badge read.
    let live = true
    queueMicrotask(() => { if (live) loadCount() })
    return () => { live = false; mounted.current = false; countRequest.current = null }
  }, [enabled, loadCount])

  useEffect(() => {
    if (tab !== 'trash') return
    loadPage()
    return () => { pageRequest.current = null; setPage(initialPage) }
  }, [tab, loadPage])

  const revalidate = useCallback(() => {
    loadCount()
    loadPage()
  }, [loadCount, loadPage])
  // The feed coalesces changes across the entire home, not just this folder.
  useWorkspaceFeed(tab ? ['**'] : [], revalidate)
  const forget = useCallback(revs => {
    setPage(p => ({ ...p, entries: p.entries.filter(e => !revs.includes(e.rev)) }))
  }, [])
  return { count, page, loadPage, revalidate, forget }
}
