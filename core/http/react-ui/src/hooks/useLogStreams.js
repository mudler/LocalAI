import { useEffect, useRef, useState } from 'react'
import { backendLogsApi, nodesApi } from '../utils/api'
import { apiUrl } from '../utils/basePath'
import { prepareLine } from '../utils/logLines'
import { shouldReconnect } from '../utils/logSocket'

const RETRY_MS = 3_000
// Lines arrive in bursts while a model loads. One paint for each burst.
const FLUSH_MS = 100
// The server keeps 1000 lines of a model. The page keeps what it saw for longer.
const KEEP = 5_000

let seq = 0

const socketUrl = path => `${window.location.protocol === 'https:' ? 'wss:' : 'ws:'}//${window.location.host}${apiUrl(path)}`
const pathOf = ({ nodeId, process }) => (nodeId
  ? `/ws/nodes/${encodeURIComponent(nodeId)}/backend-logs/${encodeURIComponent(process)}`
  : `/ws/backend-logs/${encodeURIComponent(process)}`)
const readOnce = ({ nodeId, process }) => (nodeId ? nodesApi.getBackendLogLines(nodeId, process) : backendLogsApi.getLines(process))

// The live output of several processes, one socket each.
//
//   targets   [{ key, nodeId, process, revision }]
//             process is a model ID, or "model#1" for one replica
//             revision changes when the process may be a new one. The server
//             ties a socket to the processes it knew when the socket opened,
//             so a change opens a new one.
//
// Returns { [key]: { lines, live, loading, read, received } }. `read` says that the
// log was read at least once; without it, no lines does not mean no output. `received` counts
// every line since the page opened, so a paused view can say how many are new.
export function useLogStreams(targets) {
  const [streams, setStreams] = useState({})
  const open = useRef(new Map())

  const signature = JSON.stringify(targets.map(t => [t.key, t.nodeId, t.process, t.revision]))
  useEffect(() => {
    const patch = (key, change) => setStreams(all => {
      const before = all[key] || { lines: [], live: false, loading: true, received: 0 }
      return { ...all, [key]: { ...before, ...change(before) } }
    })
    const start = target => {
      const { key } = target
      const c = { closed: false, current: null, timer: null, flush: null, pending: [], process: target.process, revision: target.revision, opened: false }
      const replace = raw => {
        c.pending = []
        const lines = (Array.isArray(raw) ? raw : []).map(l => prepareLine(l, ++seq, key))
        patch(key, before => {
          // After a new socket the same lines come again. Only later ones are new.
          const end = before.lines.at(-1)?.timestamp
          const fresh = end ? lines.length - 1 - lines.findLastIndex(l => l.timestamp === end) : lines.length
          return { lines, loading: false, read: true, received: before.received + fresh }
        })
      }
      const connect = () => {
        const ws = new WebSocket(socketUrl(pathOf(target)))
        c.current = ws
        ws.onopen = () => { c.opened = true; patch(key, () => ({ live: true })) }
        ws.onmessage = event => {
          let msg
          try { msg = JSON.parse(event.data) } catch { return }
          if (msg.type === 'initial') { replace(msg.lines); return }
          if (msg.type !== 'line' || !msg.line) return
          c.pending.push(prepareLine(msg.line, ++seq, key))
          c.flush ??= setTimeout(() => {
            const batch = c.pending
            c.pending = []
            c.flush = null
            if (batch.length > 0) patch(key, before => ({ lines: [...before.lines, ...batch].slice(-KEEP), received: before.received + batch.length }))
          }, FLUSH_MS)
        }
        ws.onerror = () => {
          // A proxy that refuses sockets still lets the lines be read once.
          if (!c.opened && !c.closed) readOnce(target).then(raw => { if (!c.closed && !c.opened) replace(raw) }, () => patch(key, () => ({ loading: false })))
        }
        ws.onclose = () => {
          if (!shouldReconnect({ closed: c.closed, current: c.current, ws })) return
          patch(key, () => ({ live: false }))
          c.timer = setTimeout(connect, RETRY_MS)
        }
      }
      c.stop = () => {
        c.closed = true
        clearTimeout(c.timer)
        clearTimeout(c.flush)
        const ws = c.current
        c.current = null
        ws?.close()
      }
      connect()
      return c
    }

    const wanted = new Map(targets.map(t => [t.key, t]))
    for (const [key, c] of open.current) {
      const t = wanted.get(key)
      if (t && t.process === c.process && t.revision === c.revision) continue
      c.stop()
      open.current.delete(key)
      // Lines of the same process stay on the page until the new socket answers.
      if (!t || t.process !== c.process) setStreams(({ [key]: _gone, ...rest }) => rest)
    }
    for (const [key, t] of wanted) if (!open.current.has(key)) open.current.set(key, start(t))
    // `signature` says everything about `targets` that matters here.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [signature])

  useEffect(() => {
    const sockets = open.current
    return () => {
      for (const c of sockets.values()) c.stop()
      sockets.clear()
    }
  }, [])

  // Empties the list of one process after the server wiped its copy.
  const clear = key => setStreams(all => (all[key] ? { ...all, [key]: { ...all[key], lines: [] } } : all))
  return { streams, clear }
}
