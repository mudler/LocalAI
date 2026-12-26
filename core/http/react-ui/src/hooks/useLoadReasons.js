import { useEffect, useRef, useState } from 'react'
import { backendLogsApi, nodesApi } from '../utils/api'
import { explainFailure } from '../utils/loadFailure'
import { prepareLine } from '../utils/logLines'

// A worker that does not answer must not hide what the server knows itself.
const WAIT_MS = 4_000

const readLog = async ({ model, node_id }) => {
  const lines = await Promise.race([
    node_id ? nodesApi.getBackendLogLines(node_id, model) : backendLogsApi.getLines(model),
    new Promise((_, reject) => { setTimeout(() => reject(new Error('timeout')), WAIT_MS) }),
  ])
  return (Array.isArray(lines) ? lines : []).map((line, i) => prepareLine(line, i, ''))
}

// Why each failed load of the attention list failed, by the ID of its item:
// what explainFailure says of the newest failure and its log, as on the log
// page. Each failure is read once.
export function useLoadReasons(attention) {
  const [reasons, setReasons] = useState({})
  const asked = useRef({})
  useEffect(() => {
    for (const { id, kind, outcomes } of attention) {
      if (kind !== 'load-failed') continue
      const outcome = outcomes[0]
      const key = `${outcome.node_id || ''}|${outcome.ended_at}`
      if (asked.current[id] === key) continue
      asked.current[id] = key
      readLog(outcome).catch(() => []).then(lines => {
        if (asked.current[id] === key) setReasons(all => ({ ...all, [id]: explainFailure(lines, outcome) }))
      })
    }
  }, [attention])
  return reasons
}
