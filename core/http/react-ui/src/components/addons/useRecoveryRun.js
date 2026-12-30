import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { newOperationId } from '../catalog/catalogState.js'
import { recoveryErrorKey } from './recoveryState.js'

// Runs the recovery actions of a page one by one: `working` is the key of the
// one that runs and `notice` says how the last one ended. `refresh` reads the
// state again after each, whatever its answer.
export function useRecoveryRun(refresh) {
  const { t } = useTranslation('addons')
  const [notice, setNotice] = useState(null)
  const [working, setWorking] = useState('')
  // One operation ID per user action, kept across retries of that action.
  const ops = useRef({})
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => { live.current = false }
  }, [])

  const run = useCallback(async (key, call, done) => {
    const operationId = ops.current[key] || (ops.current[key] = newOperationId())
    setWorking(key)
    setNotice(null)
    try {
      const out = await call(operationId)
      delete ops.current[key]
      if (live.current) setNotice({ tone: 'ok', text: done ? done(out) : t('recovery.done'), result: out })
      return out
    } catch (error) {
      if (!live.current) return null
      const k = recoveryErrorKey(error)
      // An unknown outcome keeps its operation ID: the same action repeated
      // is the same operation, and reading the state shows whether it ran.
      if (k !== 'unknownOutcome') delete ops.current[key]
      setNotice({ tone: 'error', text: t(`recovery.errors.${k}`) })
      return null
    } finally {
      if (live.current) { setWorking(''); refresh() }
    }
  }, [refresh, t])

  return { run, working, notice }
}
