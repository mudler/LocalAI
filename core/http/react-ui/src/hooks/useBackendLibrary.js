// SPDX-License-Identifier: MIT
import { useEffect, useState } from 'react'
import { addonsCatalog } from '../utils/addonsClient'

// Keep the same client-side filters and paging as the gallery table.
export function useBackendLibrary(sourceId, text, reload) {
  const [result, setResult] = useState(null)
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (!sourceId) return
    const ctl = new AbortController()
    const load = async () => {
      const entries = []
      for (let page = 1; !ctl.signal.aborted; page++) {
        const batch = await addonsCatalog.searchBackends({ sourceId, text, page }, ctl.signal)
        entries.push(...batch.entries)
        if (batch.offset + addonsCatalog.pageSize >= batch.total) break
      }
      if (!ctl.signal.aborted) setResult({ sourceId, text, reload, retry, entries })
    }
    load().catch(error => {
      if (!ctl.signal.aborted) setResult({ sourceId, text, reload, retry, error })
    })
    return () => ctl.abort()
  }, [sourceId, text, reload, retry])
  const current = result?.sourceId === sourceId && result?.text === text && result?.reload === reload && result?.retry === retry
  return {
    loading: Boolean(sourceId && !current),
    entries: current ? result?.entries : undefined,
    error: current ? result?.error : undefined,
    retry: () => setRetry(n => n + 1),
  }
}
