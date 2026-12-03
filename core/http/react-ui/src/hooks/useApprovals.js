import { useCallback, useEffect, useRef, useState } from 'react'
import { chatApprovalsApi } from '../utils/api'
import { sortApprovals } from '../utils/approvals'

const POLL_MS = 30_000

// The requests of automations that wait for the person. It reads again when
// the tab is shown, every half minute and on refresh(). A server without
// workflows answers 404 or 409: the list then stays empty and the hook stops.
export function useApprovals({ enabled = true } = {}) {
  const [items, setItems] = useState([])
  const [off, setOff] = useState(false)
  // How many times the list was read: a receipt of an answer lasts until then.
  const [reads, setReads] = useState(0)
  const stopRef = useRef(false)

  const refresh = useCallback(async () => {
    if (stopRef.current || !enabled) return
    try {
      const out = await chatApprovalsApi.list()
      setItems(sortApprovals(out?.approvals))
      setOff(Boolean(out?.approvals_off))
      setReads((n) => n + 1)
    } catch (e) {
      if (e?.status === 404 || e?.status === 409 || e?.status === 403) { stopRef.current = true; setItems([]) }
    }
  }, [enabled])

  useEffect(() => {
    if (!enabled) return undefined
    refresh()
    const timer = setInterval(refresh, POLL_MS)
    const onShow = () => { if (document.visibilityState === 'visible') refresh() }
    document.addEventListener('visibilitychange', onShow)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', onShow)
    }
  }, [refresh, enabled])

  return { items, off, reads, refresh }
}
