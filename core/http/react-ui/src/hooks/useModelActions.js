import { useCallback, useRef, useState } from 'react'
import { refreshLoadedModels } from './useLoadedModel'
import { useTranslation } from 'react-i18next'
import { backendControlApi, modelsApi } from '../utils/api'
import { deleteModel as deleteAndWatch } from '../utils/modelDelete'

// The lifecycle actions of an installed model: load it, stop it, turn it off,
// pin it, remove it. The Installed table and the model page share this so a
// button means the same thing wherever it sits.
//
//   addToast     shows the outcome.
//   afterAction  async, runs after an action succeeded, so the caller can read
//                its lists again.
//
// Stop and remove do not run at once: they set `confirmDialog`, which the
// caller renders with ConfirmDialog, and run when it is confirmed.
export function useModelActions({ addToast, afterAction }) {
  const { t } = useTranslation('models')
  const [pendingActions, setPendingActions] = useState(() => new Set())
  const [actionErrors, setActionErrors] = useState({})
  const [confirmDialog, setConfirmDialog] = useState(null)
  const after = useRef(afterAction)
  after.current = afterAction

  const setPending = useCallback((name, pending) => {
    setPendingActions(previous => {
      const next = new Set(previous)
      if (pending) next.add(name)
      else next.delete(name)
      return next
    })
  }, [])

  const runAction = useCallback(async (modelName, action, request, successMessage) => {
    setPending(modelName, true)
    setActionErrors(previous => ({ ...previous, [modelName]: null }))
    try {
      const result = await request()
      // successMessage may depend on the answer: a string, or a function of the
      // result that gives [message, tone].
      const [message, tone] = typeof successMessage === 'function' ? successMessage(result) : [successMessage, 'success']
      if (message) addToast(message, tone)
      refreshLoadedModels()
      await after.current?.()
      return true
    } catch (err) {
      setActionErrors(previous => ({
        ...previous,
        [modelName]: t('lifecycle.errors.action', { action, model: modelName, message: err.message }),
      }))
      return false
    } finally {
      setPending(modelName, false)
    }
  }, [addToast, setPending, t])

  const load = useCallback(modelName => runAction(
    modelName,
    t('lifecycle.actionNames.load'),
    () => backendControlApi.load({ model: modelName }),
    t('lifecycle.toasts.loaded', { model: modelName }),
  ), [runAction, t])

  const stop = useCallback(modelName => {
    setConfirmDialog({
      title: t('lifecycle.confirm.stopTitle'),
      message: t('lifecycle.confirm.stopMessage', { model: modelName }),
      confirmLabel: t('lifecycle.actions.stop'),
      danger: true,
      onConfirm: async () => {
        setConfirmDialog(null)
        await runAction(
          modelName,
          t('lifecycle.actionNames.stop'),
          () => backendControlApi.shutdown({ model: modelName }),
          t('lifecycle.toasts.stopped', { model: modelName }),
        )
      },
    })
  }, [runAction, t])

  const toggleState = useCallback((modelName, disabled) => {
    const operation = disabled ? 'enable' : 'disable'
    return runAction(
      modelName,
      t(`lifecycle.actionNames.${operation}`),
      () => modelsApi.toggleState(modelName, operation),
      t(`lifecycle.toasts.${operation}d`, { model: modelName }),
    )
  }, [runAction, t])

  const togglePinned = useCallback((modelName, pinned) => {
    const operation = pinned ? 'unpin' : 'pin'
    return runAction(
      modelName,
      t(`lifecycle.actionNames.${operation}`),
      () => modelsApi.togglePinned(modelName, operation),
      t(`lifecycle.toasts.${operation}ned`, { model: modelName }),
    )
  }, [runAction, t])

  // onDeleted runs only when the model really went.
  const remove = useCallback((modelName, onDeleted) => {
    setConfirmDialog({
      title: t('lifecycle.confirm.deleteTitle'),
      message: t('lifecycle.confirm.deleteMessage', { model: modelName }),
      confirmLabel: t('lifecycle.actions.delete'),
      danger: true,
      onConfirm: async () => {
        setConfirmDialog(null)
        const deleted = await runAction(
          modelName,
          t('lifecycle.actionNames.delete'),
          () => deleteAndWatch(modelName, { remove: modelsApi.deleteByName, getStatus: modelsApi.getJobStatus }),
          // A delete behind other model operations waits in the queue, and its
          // files stay until it runs: say so instead of "deleted".
          result => result?.state === 'queued'
            ? [t('lifecycle.toasts.deleteQueued', { model: modelName }), 'info']
            : [t('lifecycle.toasts.deleted', { model: modelName }), 'success'],
        )
        if (deleted) onDeleted?.()
      },
    })
  }, [runAction, t])

  const reload = useCallback(() => runAction(
    'models',
    t('lifecycle.actionNames.reload'),
    modelsApi.reload,
    t('lifecycle.toasts.reloaded'),
  ), [runAction, t])

  return { pendingActions, actionErrors, confirmDialog, setConfirmDialog, load, stop, toggleState, togglePinned, remove, reload }
}
