import { useCallback, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

// A pause or resume stays busy until the operations feed has been refreshed.
export function usePauseResume({ pauseOperation, resumeOperation }, addToast) {
  const { t } = useTranslation('operate')
  const [pending, setPending] = useState(null)
  const inFlight = useRef(false)
  const request = useCallback(async (action, jobID) => {
    if (inFlight.current) return
    inFlight.current = true
    setPending({ action, jobID })
    try {
      const operation = action === 'pause' ? pauseOperation : resumeOperation
      await operation(jobID)
    } catch (err) {
      const details = { message: err.message }
      const message = action === 'pause' ? t('activity.pauseFailed', details) : t('activity.resumeFailed', details)
      addToast?.(message, 'error')
    } finally {
      inFlight.current = false
      setPending(null)
    }
  }, [pauseOperation, resumeOperation, addToast, t])
  return {
    pause: (jobID) => request('pause', jobID),
    resume: (jobID) => request('resume', jobID),
    pending,
  }
}
