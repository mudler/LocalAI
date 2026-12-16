import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { filesApi } from '../utils/api'
import { useTrashReads } from './useTrashReads'
import { invalidate, useWorkspaceFeed } from './useWorkspaceFeed'
import { deleteEntries, undoAll, visibleEntries, visibleTrash, withPaths } from '../utils/workspaceOps'

// The parent of a path inside the home: "/a/b" -> "/a", "/a" -> "/".
export const parentOf = (path) => {
  const i = path.lastIndexOf('/')
  return i <= 0 ? '/' : path.slice(0, i)
}

// "/a" + "b" -> "/a/b"; "/" + "b" -> "/b".
export const joinPath = (dir, name) => (dir === '/' ? `/${name}` : `${dir}/${name}`)

// State of the workspace page: the open folder, its entries, the Trash, the
// history of the folder and the search results. A 409 answer means files are
// off on this server; `off` then holds the reason.
export function useWorkspace(initialPath = '/', tab) {
  const [path, setPath] = useState(initialPath)
  const [allEntries, setEntries] = useState([])
  // Paths of entries that a delete or a move is still working on. The list
  // hides them at once; the request runs in the background.
  const [pending, setPending] = useState(() => new Set())
  const entries = useMemo(() => visibleEntries(allEntries, pending), [allEntries, pending])
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false) // the open folder was read at least once
  const [loadError, setLoadError] = useState(null) // the read of the folder failed
  const [maxFileSize, setMaxFileSize] = useState(0)
  const [error, setError] = useState('')
  const [off, setOff] = useState('')
  const { count: trashCount, page: trashPage, loadPage, revalidate, forget } = useTrashReads(tab)
  const allTrash = trashPage.entries
  // Revisions of Trash entries that a permanent delete is working on: hidden.
  const [hiddenRevs, setHiddenRevs] = useState(() => new Set())
  // Revisions that an undo or a restore is working on: shown with a marker.
  const [restoring, setRestoring] = useState(() => new Set())
  // Paths of archives that an extract is working on: shown with a marker.
  const [extracting, setExtracting] = useState(() => new Set())
  const trash = useMemo(() => visibleTrash(allTrash, hiddenRevs), [allTrash, hiddenRevs])
  // What the last permanent delete removed: { files, folders, bytes } or null.
  const [purged, setPurged] = useState(null)
  const [history, setHistory] = useState([])
  const [hits, setHits] = useState(null) // null: no search; an array: its results
  // How many documents the last search could not look into yet: their text is
  // still being read on the server.
  const [indexing, setIndexing] = useState(0)
  const [limited, setLimited] = useState(false)
  const [busy, setBusy] = useState(false)
  const loadedRef = useRef(false)
  const folderRequest = useRef(null)
  const live = useRef(true)
  const pathRef = useRef(path)
  pathRef.current = path

  // A failed call: files off, or an error to show.
  const fail = useCallback((e) => {
    if (e?.status === 409 && e.body?.error?.type === 'files_off') {
      setOff(e.body.error.message)
      return
    }
    setError(e?.message || 'The request failed.')
  }, [])

  // quiet skips the loading state: a refresh that the change feed starts must
  // not blank the list the user is looking at.
  const refresh = useCallback(async (at = pathRef.current, { quiet = false } = {}) => {
    if (!live.current) return
    const request = Symbol()
    folderRequest.current = request
    if (!quiet) setLoading(true)
    try {
      const list = await filesApi.list(at)
      if (request !== folderRequest.current || pathRef.current !== at) return
      setEntries(list.entries || [])
      setMaxFileSize(list.max_file_size || 0)
      setOff('')
      setLoadError(null)
      loadedRef.current = true
      setLoaded(true)
    } catch (e) {
      if (request !== folderRequest.current || pathRef.current !== at) return
      if (e?.status === 409 && e.body?.error?.type === 'files_off') fail(e)
      // A quiet refresh that fails keeps the list on screen.
      else if (!quiet || !loadedRef.current) setLoadError(e)
    } finally {
      if (request === folderRequest.current) setLoading(false)
    }
  }, [fail])

  const loadHistory = useCallback(async () => {
    try {
      const h = await filesApi.history(pathRef.current)
      setHistory(h.entries || [])
    } catch (e) {
      fail(e)
    }
  }, [fail])

  const open = useCallback((next) => {
    if (next !== pathRef.current) {
      setEntries([])
      setLoadError(null)
      loadedRef.current = false
      setLoaded(false)
    }
    setPath(next)
    pathRef.current = next
    setHits(null)
    refresh(next)
  }, [refresh])

  useEffect(() => {
    live.current = true
    refresh(initialPath)
    return () => { live.current = false; folderRequest.current = null }
  }, [])  // eslint-disable-line react-hooks/exhaustive-deps

  // A change to the open folder, from another tab, a chat, a trigger or another
  // client, reads it again. The feed's paths have no leading slash.
  const folderGlob = path === '/' ? '*' : `${path.slice(1)}/*`
  useWorkspaceFeed([folderGlob], () => { refresh(pathRef.current, { quiet: true }) })

  // Runs a change, then reads the folder again.
  const act = useCallback(async (fn) => {
    setBusy(true)
    setError('')
    try {
      const out = await fn()
      await refresh()
      return out
    } catch (e) {
      fail(e)
      return null
    } finally {
      setBusy(false)
    }
  }, [refresh, fail])

  // A new empty file, which the page then opens.
  const touch = useCallback((name) => act(async () => {
    const node = await filesApi.upload(joinPath(pathRef.current, name), new Blob([]))
    if (node?.path) invalidate(node.path, node.rev)
    return node
  }), [act])

  const mkdir = useCallback((name) => act(() => filesApi.mkdir(joinPath(pathRef.current, name))), [act])
  const rename = useCallback((entry, name) => act(() => filesApi.move(entry.path, joinPath(parentOf(entry.path), name))), [act])

  // track puts keys in a set state while fn runs, without the busy state of
  // the page, and takes them out once the folder was read again
  // quietly. It returns what fn returns, or null when fn failed (the error
  // shows).
  const track = useCallback(async (setSet, keys, fn, changesTrash = false) => {
    if (!live.current) return null
    setSet(p => withPaths(p, keys, true))
    setError('')
    try {
      const out = await fn()
      return live.current ? out : null
    } catch (e) {
      fail(e)
      return null
    } finally {
      if (changesTrash) revalidate()
      await refresh(pathRef.current, { quiet: true })
      setSet(p => withPaths(p, keys, false))
    }
  }, [refresh, fail, revalidate])

  // runHidden hides paths while fn runs: the list stays usable while the
  // server works, and a failure brings the entries back.
  const runHidden = useCallback((paths, fn) => track(setPending, paths, fn), [track])

  // extract unpacks an archive into a new folder next to it. The row shows a
  // marker meanwhile. It returns the answer of the server, or null when it
  // failed (the error shows).
  const extract = useCallback((entry) => track(setExtracting, [entry.path], () => filesApi.extract(entry.path)), [track])

  // move sends entries into the folder dest. It returns the revision of each
  // move, for Undo, or null when one failed (the error shows; the moves before
  // it stay). The entries leave the list at once.
  const move = useCallback((list, dest) => runHidden(list.map(e => e.path), async () => {
    const revs = []
    for (const e of list) {
      if (!live.current) return null
      const node = await filesApi.move(e.path, joinPath(dest, e.name))
      if (node?.rev) revs.push(node.rev)
    }
    return revs
  }), [runHidden])

  // removeMany moves entries to the Trash and returns the revisions that undo
  // restores, newest first. A big folder takes long to delete on the server, so
  // the entries leave the list at once and the page stays usable meanwhile.
  const removeMany = useCallback((list) => track(setPending, list.map(e => e.path), () => deleteEntries(filesApi, list, () => live.current), true), [track])

  // undoRevs reverts change sets, newest first, as Undo of a toast does. A
  // Trash entry stays in the Trash, with a marker, until the server answers:
  // what comes back does not show in the list before it exists.
  const undoRevs = useCallback((revs) => track(setRestoring, revs, () => undoAll(filesApi, revs, () => live.current), true), [track])
  const restore = useCallback((rev) => track(setRestoring, [rev], async () => {
    const out = await filesApi.undo(rev)
    forget([rev])
    return out
  }, true), [track, forget])

  // Permanent deletes. The server counts what it removed; the page says so.
  // The Trash rows leave at once, and come back when the request fails.
  const purge = useCallback((rev) => track(setHiddenRevs, [rev], async () => {
    const res = await filesApi.purgeTrash(rev)
    forget([rev])
    setPurged(res)
    return res
  }, true), [track, forget])
  const emptyTrash = useCallback(() => track(setHiddenRevs, allTrash.map(e => e.rev), async () => {
    const res = await filesApi.emptyTrash()
    forget(allTrash.map(e => e.rev))
    setPurged(res)
    return res
  }, true), [track, allTrash, forget])

  const search = useCallback(async (text) => {
    if (!text.trim()) { setHits(null); return }
    try {
      const res = await filesApi.search(text.trim())
      setHits(res.hits || [])
      setIndexing(res.indexing || 0)
      setLimited(res.limited === true)
    } catch (e) {
      fail(e)
    }
  }, [fail])

  return {
    path, entries, loading, loaded, loadError, maxFileSize, error, off, trash, trashCount, trashPage, loadPage, purged, history, hits, indexing, limited, busy, restoring, extracting,
    open, refresh, loadHistory, touch, mkdir, rename, extract, move, removeMany, undoRevs, restore, purge, emptyTrash, search,
    clearPurged: () => setPurged(null),
    clearError: () => setError(''), clearSearch: () => setHits(null),
  }
}
