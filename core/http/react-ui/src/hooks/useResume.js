import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'

// Resumes a paused install and says so when the server could not. `pending` is
// the jobID the server is asked about.
export function useResume(resumeOperation, addToast) {
  const { t } = useTranslation('operate')
  const [pending, setPending] = useState('')
  const request = useCallback(async (jobID) => {
    setPending(jobID)
    try {
      await resumeOperation(jobID)
    } catch (err) {
      addToast?.(t('activity.resumeFailed', { message: err.message }), 'error')
    } finally {
      setPending('')
    }
  }, [resumeOperation, addToast, t])
  return { request, pending }
}
