import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { backendsApi, modelsApi, nodesApi, operationsApi } from '../utils/api'

// Asks again for the work of a record of the history. A job that was paused
// kept its partial download and goes on; one that was cancelled starts over.
// Resolves to true when the server took it.
export function useRecordRetry(addToast) {
  const { t } = useTranslation('operate')
  return useCallback(async (record) => {
    // The id of a node-scoped record carries the node; its name is the backend.
    const target = record.nodeID ? record.name : (record.id || record.name)
    try {
      if (record.isBackend) {
        const upgrade = record.taskType === 'upgrade'
        if (record.nodeID) await (upgrade ? nodesApi.upgradeBackend(record.nodeID, target) : nodesApi.installBackend(record.nodeID, target))
        else await (upgrade ? backendsApi.upgrade(target) : backendsApi.install(target))
      } else {
        // The server replays the stored request, so an install by URL or of a
        // chosen variant comes back as it was asked. Without one: by name.
        try {
          await operationsApi.retry(record.jobID)
        } catch (err) {
          if (err.status !== 404) throw err
          await modelsApi.install(target)
        }
      }
      addToast?.(t('activity.startedAgain', { name: record.name }), 'info')
      return true
    } catch (err) {
      addToast?.(t('activity.retryFailed', { message: err.message }), 'error')
      return false
    }
  }, [addToast, t])
}
