import { useCallback, useEffect, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { addonsApi } from '../../utils/addonsClient'
import { usePolling } from '../../hooks/usePolling'
import { APPROVED_EVENT, approvalTarget, approvedAddons, dropApproval, isSetupSkipped, rememberRedirect, setApprovalUser, userMoved, wasRedirected } from '../../utils/setupPage'

const DIALOG = '[role="dialog"], [role="alertdialog"], dialog'
const dialogOpen = () => [...document.querySelectorAll(DIALOG)]
  .some(el => el.checkVisibility?.({ visibilityProperty: true }) ?? true)

// Takes the administrator who just approved the setup add-on to its page, if
// they are still where they approved. It sits in the app shell to see them
// leave. It asks the server only while an approval waits.
export default function SetupAfterApproval({ enabled }) {
  const { user } = useAuth()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const [waiting, setWaiting] = useState(false)
  useEffect(() => { setApprovalUser(user?.id) }, [user?.id])
  useEffect(() => { userMoved() }, [pathname])
  useEffect(() => {
    const wake = () => setWaiting(true)
    // What is typed into the dialog of an approval is not work on the page.
    const typed = (event) => { if (!event.target.closest?.(DIALOG)) userMoved() }
    window.addEventListener(APPROVED_EVENT, wake)
    document.addEventListener('input', typed, true)
    return () => {
      window.removeEventListener(APPROVED_EVENT, wake)
      document.removeEventListener('input', typed, true)
    }
  }, [])
  const look = useCallback(async () => {
    if (approvedAddons().length === 0) { setWaiting(false); return }
    const from = window.location.pathname
    let setup
    try {
      setup = (await addonsApi.apps.read(AbortSignal.timeout(8000))).setup
    } catch {
      return
    }
    // Read again: the person may have moved while the server answered. An open
    // dialog is waited for.
    if (window.location.pathname !== from || dialogOpen()) return
    const path = approvalTarget({
      setup, approved: approvedAddons(),
      redirected: wasRedirected(user?.id, setup?.addonId), skipped: isSetupSkipped(setup?.addonId),
    })
    if (!path) return
    rememberRedirect(user?.id, setup.addonId)
    dropApproval(setup.addonId)
    navigate(path)
  }, [user?.id, navigate])
  usePolling(look, 2000, { enabled: enabled && waiting })
  return null
}
