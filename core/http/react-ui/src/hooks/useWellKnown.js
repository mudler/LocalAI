import { useCallback, useContext, useEffect, useSyncExternalStore } from 'react'
import { AuthContext } from '../context/authState'
import { readLastSeen, writeLastSeen } from '../utils/lastSeen'
import { apiUrl } from '../utils/basePath'
import { createWellKnownApi, createWellKnownStore, wellKnownPath } from '../utils/wellKnown'
import { useWorkspaceFeed, invalidate } from './workspaceFeed'

export const wellKnownApi = createWellKnownApi({ fetch: (...a) => window.fetch(...a), url: apiUrl })

// One copy of each document for the tab, shared by every useWellKnown.
export const wellKnownStore = createWellKnownStore({ api: wellKnownApi, onOwnWrite: (path) => invalidate(path) })

// The files that draw the first frame of Home (the identity and the sections,
// the setups and the shortcuts row). Their last known copy is kept per account, so the next visit
// shows them at once and the read then confirms or changes them.
const REMEMBERED = new Set(['persona', 'user', 'home', 'ui', 'setups', 'shortcuts'])

const schemaCache = new Map()

// loadSchema fetches the JSON Schema of a kind once per page load.
export function loadSchema(name) {
  if (!schemaCache.has(name)) {
    const p = wellKnownApi.schema(name).catch((e) => { schemaCache.delete(name); throw e })
    schemaCache.set(name, p)
  }
  return schemaCache.get(name)
}

// useWellKnown reads one well-known file and keeps it fresh: it reads again
// when the change feed says the file changed, whoever wrote it. Every reader of
// one file in the tab shares one copy (wellKnownStore), so a save made in one
// place (the shortcuts editor, the Appearance tab, a pin) shows in all of them
// without a second read. A save goes through the server, which validates it,
// and tells the feed of this tab, so its echo is not read again.
//
// It returns { doc, error, loading, reload, save, revert }. doc is the server's
// answer (data, version, valid, errors, fallback, prefilled). An error of a
// save is thrown to the caller, which shows it next to the form.
export function useWellKnown(name, { file, enabled = true } = {}) {
  const path = wellKnownPath(name, file)
  const on = enabled && !!path
  const user = useContext(AuthContext)?.user
  const scope = !file && REMEMBERED.has(name) ? `wk.${user?.id || 'anon'}.${name}` : ''
  if (scope && on) wellKnownStore.seed(name, file, readLastSeen(scope))
  const subscribe = useCallback((fn) => wellKnownStore.subscribe(name, file, fn), [name, file])
  const getSnapshot = useCallback(() => wellKnownStore.snapshot(name, file), [name, file])
  const snap = useSyncExternalStore(subscribe, getSnapshot)

  const reload = useCallback(async () => {
    if (on) await wellKnownStore.load(name, file)
  }, [name, file, on])

  useEffect(() => { reload() }, [reload])
  useEffect(() => {
    if (scope && on && snap.loaded && !snap.error && snap.doc) writeLastSeen(scope, snap.doc)
  }, [scope, on, snap.loaded, snap.error, snap.doc])
  useWorkspaceFeed(on ? [path] : [], () => { reload() })

  // version overrides the version every reader shows, for a save that answers
  // a conflict on top of the newer file.
  const save = useCallback((values, { replace = false, version } = {}) => (
    wellKnownStore.save(name, values, { replace, version, file })
  ), [name, file])

  const revert = useCallback(() => wellKnownStore.revert(name, file), [name, file])

  return {
    doc: on ? snap.doc : null,
    error: on ? snap.error : null,
    loading: on && !snap.loaded,
    reload,
    save,
    revert,
    path,
  }
}
