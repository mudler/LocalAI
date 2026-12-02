import { useEffect, useState } from 'react'
import { addonsApi } from '../utils/addonsClient'
import { WAITING_PATH, watchWaiting } from '../utils/waitingChanges'

const NONE = []

// The person's add-on changes that wait for a confirmation (a write on a
// connection that asks first, or a tool that always asks), for the inbox badge,
// the inbox panel and the Add-ons page. It reads by the rules of the change
// proposals of the chats (usePendingChanges): at once, when the tab is shown,
// every minute, when a change was decided or a chat drew a new one; a server
// without add-ons for this person (403, 404, 409) is not asked again.
export function useWaitingAddonChanges({ enabled = true, api = addonsApi } = {}) {
  const [rows, setRows] = useState(NONE)
  useEffect(() => {
    if (!enabled) { setRows(NONE); return undefined }
    const watch = watchWaiting({ read: (opts) => api.call(WAITING_PATH, opts), onRows: setRows })
    return watch.stop
  }, [enabled, api])
  return { rows, count: rows.length }
}
