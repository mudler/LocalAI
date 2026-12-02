// The server settings of the local server: the saved view, the drafts, and the
// saves. Runtime settings are saved as they are chosen; startup ones wait for
// Apply.
import { useCallback, useEffect, useState } from 'react'
import type { ServerSettingsChanges, ServerSettingsView } from '../shared/types'
import { useBridge } from './bridge'
import { startupDrafts } from './serverSettingsModel'
import { serverSetting } from '../core/serverSettings'
import { S } from './strings'

export function useServerSettings(serverState: string | undefined) {
  const b = useBridge()
  const [view, setView] = useState<ServerSettingsView>()
  const [drafts, setDrafts] = useState<ServerSettingsChanges>({})
  const [note, setNote] = useState<string>()
  const [error, setError] = useState<string>()

  // Read again when the server starts or stops: it owns the runtime values.
  useEffect(() => {
    let live = true
    void b.getServerSettings?.().then((v) => live && setView(v)).catch(() => undefined)
    return () => {
      live = false
    }
  }, [b, serverState])

  const draft = useCallback((flag: string, value: string | null | undefined) => {
    setDrafts((d) => {
      const next = { ...d }
      if (value === undefined) delete next[flag]
      else next[flag] = value
      return next
    })
  }, [])

  /** Saves `changes`; the drafts it saved go away. Returns false when refused. */
  const save = async (changes: ServerSettingsChanges): Promise<boolean> => {
    setError(undefined)
    setNote(undefined)
    try {
      const r = await b.saveServerSettings?.(changes)
      if (!r) return false
      if (!r.ok) {
        const label = r.flag ? serverSetting(r.flag)?.label : undefined
        setError(`${label ? `${label}: ` : ''}${S.server.saveFailed[r.reason]}`)
        return false
      }
      setView(r.view)
      setDrafts((d) => Object.fromEntries(Object.entries(d).filter(([f]) => !(f in changes))))
      return true
    } catch {
      setError(S.settings.saveFailed)
      return false
    }
  }

  /** A runtime setting, saved now. */
  const commit = async (flag: string, value: string | null) => {
    const running = view?.running
    if (await save({ [flag]: value })) {
      const label = serverSetting(flag)!.label
      setNote(running ? S.server.applied(label) : S.server.savedNext(label))
    }
  }

  const pending = startupDrafts(drafts)
  const discard = () => setDrafts({})
  return { view, drafts, pending, draft, commit, save, discard, note, error }
}
