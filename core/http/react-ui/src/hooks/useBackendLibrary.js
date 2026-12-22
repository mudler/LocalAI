// SPDX-License-Identifier: MIT
import { useEffect, useState } from 'react'
import { addonsCatalog } from '../utils/addonsClient'

async function searchLibrary(sourceId, text, signal) {
  const entries = []
  for (let page = 1; !signal.aborted; page++) {
    const batch = await addonsCatalog.searchBackends({ sourceId, text, page }, signal)
    entries.push(...batch.entries)
    if (batch.offset + addonsCatalog.pageSize >= batch.total) break
  }
  return entries
}

// Query each custom source so an unavailable library does not hide the others.
export function useBackendLibrary(sources, text, reload) {
  const [result, setResult] = useState(null)
  const [retry, setRetry] = useState(0)

  useEffect(() => {
    if (!sources.length) return
    const ctl = new AbortController()
    const load = async () => {
      const entries = []
      const failures = []
      for (const source of sources) {
        if (ctl.signal.aborted) return
        try {
          entries.push(...await searchLibrary(source.id, text, ctl.signal))
        } catch (error) {
          failures.push({ source, error })
        }
      }
      if (!ctl.signal.aborted) setResult({ sources, text, reload, retry, entries, failures })
    }
    load()
    return () => ctl.abort()
  }, [sources, text, reload, retry])

  const current = result?.sources === sources && result?.text === text && result?.reload === reload && result?.retry === retry
  return {
    loading: Boolean(sources.length && !current),
    entries: current ? result.entries : undefined,
    failures: current ? result.failures : undefined,
    retry: () => setRetry(n => n + 1),
  }
}
