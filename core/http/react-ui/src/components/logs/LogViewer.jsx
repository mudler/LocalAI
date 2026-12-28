/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { backendLogsApi } from '../../utils/api'
import { crashOfLoad, endingText, newestFirst, runEvents } from '../../utils/backendRuns'
import { copyToClipboard } from '../../utils/clipboard'
import { workerPath } from '../../utils/entityLinks'
import { explainFailure } from '../../utils/loadFailure'
import { buildRows, clockOf, filterLines, lineAt, linesAsText, mergeLines } from '../../utils/logLines'
import { LOCAL, MAX_STREAMS, pickCopy, shownCopies } from '../../utils/logModels'
import { useLogStreams } from '../../hooks/useLogStreams'
import HomeUndoToast from '../home/HomeUndoToast'
import Icon from '../Icon'
import { Button, EmptyState, PageLoading, SearchField, Segmented, StatusChip, Switch } from '../ui'
import LogCrash from './LogCrash'
import LogFailure from './LogFailure'
import LogRows from './LogRows'
import './logs.css'

const TONE = { failed: 'error', crashed: 'error', loaded: 'ok', offline: 'idle', stopped: 'idle', idle: 'idle' }
const STATE_ICON = { failed: 'alert-circle', crashed: 'alert-circle', loaded: 'check-circle', offline: 'plug-off', stopped: 'stop', idle: 'circle' }
const NONE = []

// How long a Clear waits before the copy on the server is wiped. The lines are
// hidden at once and this wait is the undo: the call itself has none.
const CLEAR_UNDO_MS = 6000
// A scroll this soon after a wheel, a touch or a key is the person's own. Any
// other scroll comes from the lines that arrive.
const INPUT_MS = 700
const NEAR_END = 24

// The log viewer: the Logs page, the log page of a worker and the Logs tab of a
// model use it. It shows one model, on this server or on its workers.
//
//   modelId     the model
//   model       its entry of useLogModels, or null when the server has none
//   cluster     the server has workers
//   refresh     reads the state of the models again
//   heading     draw the name of the model (a page that has it leaves it out)
//   nodeId      only this worker; the page around it names the worker
//   replica     the replica to show (null: all), and onReplica(n | null)
//   addToast    the toast of the app shell
//
// The workers shown, the linked line and the replica are in the address
// (?worker=, ?from=, ?replica=, ?run= for one process that ended), so a link opens the same view.
export default function LogViewer({ modelId, model, cluster = false, refresh, heading = true, nodeId, nodeName, replica: fixedReplica, onReplica, addToast }) {
  const { t } = useTranslation('operate')
  const [params, setParams] = useSearchParams()
  const from = params.get('from')
  const picked = params.getAll('worker')

  const [level, setLevel] = useState('all')
  const [query, setQuery] = useState('')
  const [onlyMatches, setOnlyMatches] = useState(false)
  const [times, setTimes] = useState(true)
  const [wrap, setWrap] = useState(true)
  const [fold, setFold] = useState(true)
  const [ownTimes, setOwnTimes] = useState(false)
  const [showStream, setShowStream] = useState(false)
  const [options, setOptions] = useState(false)
  const [openFolds, setOpenFolds] = useState(() => new Set())
  const [mark, setMark] = useState(null) // { timestamp, source }
  const [currentSeq, setCurrentSeq] = useState(0)
  const [following, setFollowing] = useState(true)
  const [pausedAt, setPausedAt] = useState(0)
  const [clearedTo, setClearedTo] = useState(null) // ms; lines up to it are hidden

  // ---- what is shown -------------------------------------------------------
  const copies = useMemo(() => {
    const all = model?.copies || NONE
    if (nodeId === undefined) return all
    const own = all.filter(c => c.nodeId === nodeId)
    return own.length > 0 ? own : [{ nodeId, name: nodeName || nodeId, state: 'idle', replicas: NONE, hasLog: false, outcome: null, offline: false, backend: '', runs: NONE, reportedAt: null, current: false }]
  }, [model, nodeId, nodeName])
  const nameOfCopy = useCallback(c => (c.nodeId === LOCAL ? t('logs.thisServer') : c.name), [t])
  const shown = shownCopies(copies, picked)
  const many = copies.length > 1
  const merged = shown.length > 1
  const single = shown.length === 1 ? shown[0] : null
  const urlReplica = params.get('replica')
  const replica = nodeId !== undefined ? fixedReplica ?? null : single && urlReplica !== null && single.replicas.includes(Number(urlReplica)) ? Number(urlReplica) : null

  // The processes of the shown log, and the one that the address picks.
  const process = replica === null ? modelId : `${modelId}#${replica}`
  const runs = useMemo(() => shown.flatMap(c => c.runs).filter(r => replica === null || r.replica === replica || r.process === process),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `shown` is a new list on each render
    [copies, params, replica, process])
  const ended = single && !single.offline && runs.length > 1 ? newestFirst(runs).filter(r => r.status !== 'running') : NONE
  const onlyRun = ended.find(r => r.id === params.get('run')) || null

  const targets = shown.map(c => ({
    key: c.nodeId || 'server',
    nodeId: c.nodeId,
    process,
    run: onlyRun?.id,
    offline: c.offline || undefined,
    revision: `${c.state}|${c.replicas.join()}|${c.outcome?.ended_at || ''}|${c.runs[0]?.id || ''}`,
  }))
  const { streams, clear: emptyStream } = useLogStreams(targets)
  const keys = targets.map(x => x.key).join('\n')
  const lines = useMemo(() => {
    const all = mergeLines((keys ? keys.split('\n') : []).map(key => streams[key]?.lines || NONE))
    return clearedTo === null ? all : all.filter(l => l.ms > clearedTo)
  }, [streams, keys, clearedTo])
  const events = useMemo(() => runEvents(onlyRun ? [onlyRun] : runs, Object.fromEntries((keys ? keys.split('\n') : []).map(key => [key, streams[key]?.lines || NONE])))
    .filter(e => clearedTo === null || e.ms > clearedTo), [runs, onlyRun, streams, keys, clearedTo])
  const states = targets.map(x => streams[x.key])
  const loading = targets.length > 0 && states.every(s => !s || s.loading)
  // A worker that does not answer and a process that ended have nothing live.
  const live = targets.every((x, i) => x.offline || x.run || states[i]?.live)
  const received = states.reduce((n, s) => n + (s?.received || 0), 0)
  const running = shown.some(c => c.state === 'loaded')

  // ---- why it failed -------------------------------------------------------
  const failures = shown.filter(c => c.outcome?.status === 'failed').sort((a, b) => Date.parse(b.outcome.ended_at) - Date.parse(a.outcome.ended_at))
  const failure = failures[0] || null
  const failureStream = failure ? streams[failure.nodeId || 'server'] : null
  const failureLines = failureStream?.lines
  const why = useMemo(() => (failure ? explainFailure(failureLines || NONE, failure.outcome) : null), [failure, failureLines])

  const failureCrash = failure ? crashOfLoad(failure.runs, failure.outcome) : null
  // The newest crash of the shown copies that do not run.
  const crashed = shown.filter(c => c.state === 'crashed').sort((a, b) => Date.parse(b.runs[0].ended_at) - Date.parse(a.runs[0].ended_at))[0] || null
  const crashLine = crashed ? (streams[crashed.nodeId || 'server']?.lines || NONE).findLast(l => l.run === crashed.runs[0].id && l.level === 'error') || null : null

  // ---- rows ----------------------------------------------------------------
  const markSeq = useMemo(() => (mark ? lines.find(l => l.timestamp === mark.timestamp && l.source === mark.source)?.seq || 0 : 0), [mark, lines])
  const { rows, hits, counts } = useMemo(
    () => buildRows(lines, { level, query, onlyMatches, fold, merged, open: openFolds, mark: markSeq, ownTimes, events }),
    [lines, level, query, onlyMatches, ownTimes, fold, merged, openFolds, markSeq, events],
  )
  const names = useMemo(() => new Map(copies.map(c => [c.nodeId || 'server', nameOfCopy(c)])), [copies, nameOfCopy])
  const nameOf = useCallback(line => names.get(line.source) || '', [names])

  // ---- scroll --------------------------------------------------------------
  const box = useRef(null)
  const inner = useRef(null)
  const input = useRef({ at: 0, held: false, top: 0 })
  const goal = useRef(0) // seq to bring into view once its row is drawn
  const touch = () => { input.current.at = performance.now(); goal.current = 0 }

  const pause = useCallback(() => {
    setFollowing(on => { if (on) setPausedAt(received); return false })
  }, [received])
  const resume = () => { goal.current = 0; setFollowing(true) }
  const showSeq = useCallback(seq => { goal.current = seq; pause() }, [pause])

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return undefined
    if (goal.current) {
      // Rows out of sight have an estimated height until the browser draws
      // them, so the place is corrected over the next frames. The goal stays set
      // until then: a render in between starts the correction again.
      const seq = goal.current
      let frame = 0
      let left = 6
      const step = () => {
        const row = el.querySelector(`[data-seq="${seq}"]:not(.lx-row--fold)`)
        if (!row) return
        el.scrollTop += row.getBoundingClientRect().top - el.getBoundingClientRect().top - el.clientHeight * 0.4
        if (--left > 0) frame = requestAnimationFrame(step)
        else goal.current = 0
      }
      step()
      return () => cancelAnimationFrame(frame)
    }
    if (following) el.scrollTop = el.scrollHeight
    return undefined
  }, [rows, following, currentSeq, markSeq])

  const hasBox = rows.length > 0
  useEffect(() => {
    if (!following || !hasBox || !inner.current) return undefined
    const size = new ResizeObserver(() => { if (box.current) box.current.scrollTop = box.current.scrollHeight })
    size.observe(inner.current)
    return () => size.disconnect()
  }, [following, hasBox])

  const onScroll = () => {
    const el = box.current
    const { at, held, top } = input.current
    input.current.top = el.scrollTop
    if (!held && performance.now() - at > INPUT_MS) return
    if (el.scrollHeight - el.scrollTop - el.clientHeight < NEAR_END) resume()
    else if (el.scrollTop < top) pause()
  }

  // ---- the linked line -----------------------------------------------------
  // The address names a line: show it once it has arrived.
  const handled = useRef('')
  useEffect(() => {
    if (!from || handled.current === from || lines.length === 0) return
    const line = lineAt(lines, from)
    if (!line) return
    handled.current = from
    setMark({ timestamp: line.timestamp, source: line.source })
    showSeq(line.seq)
  }, [from, lines, showSeq])
  // Without one, a failed load opens at the line that says why.
  const whyLine = why?.line || null
  useEffect(() => {
    const key = failure?.outcome.ended_at
    if (from || !whyLine || handled.current === key) return
    handled.current = key
    setMark({ timestamp: whyLine.timestamp, source: whyLine.source })
    showSeq(whyLine.seq)
  }, [from, whyLine, failure, showSeq])

  const showLine = line => {
    setLevel('all')
    setOnlyMatches(false)
    setMark({ timestamp: line.timestamp, source: line.source })
    showSeq(line.seq)
  }
  const patchParams = useCallback(change => setParams(current => {
    const next = new URLSearchParams(current)
    change(next)
    return next
  }, { replace: true }), [setParams])
  const linkLine = useCallback(async line => {
    handled.current = line.timestamp
    setMark({ timestamp: line.timestamp, source: line.source })
    pause()
    const url = new URL(window.location.href)
    url.searchParams.set('from', line.timestamp)
    patchParams(next => next.set('from', line.timestamp))
    const copied = await copyToClipboard(url.toString())
    addToast?.(copied ? t('logs.linkCopied') : t('logs.linkSet'), 'success')
  }, [addToast, patchParams, pause, t])
  const toggleFold = useCallback(key => {
    pause()
    setOpenFolds(current => {
      const next = new Set(current)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }, [pause])

  // ---- search --------------------------------------------------------------
  const needle = query.trim().toLowerCase()
  const hitAt = hits.findIndex(h => h.seq === currentSeq)
  const goTo = line => { setCurrentSeq(line?.seq || 0); if (line) showSeq(line.seq) }
  const search = value => {
    setQuery(value)
    const q = value.trim()
    // The newest match first: it is the closest to where the reader was.
    goTo(q ? filterLines(lines, { level, query: q, onlyMatches: true, ownTimes }).at(-1) : null)
  }
  const step = by => hits.length > 0 && goTo(hits[(Math.max(hitAt, by > 0 ? -1 : 0) + by + hits.length) % hits.length])

  // ---- actions -------------------------------------------------------------
  const visible = () => linesAsText(filterLines(lines, { level, query, onlyMatches, ownTimes }), merged ? nameOf : undefined)
  const copyAll = async () => {
    const count = filterLines(lines, { level, query, onlyMatches, ownTimes }).length
    const ok = await copyToClipboard(visible())
    addToast?.(ok ? t('logs.copied', { count }) : t('logs.copyFailed'), ok ? 'success' : 'error')
  }
  const download = () => {
    const url = URL.createObjectURL(new Blob([`${visible()}\n`], { type: 'text/plain' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `${[modelId, single?.nodeId ? single.name : ''].filter(Boolean).join('-').replace(/[^\w.-]+/g, '-')}-${clockOf(Date.now()).day}.log`
    a.click()
    URL.revokeObjectURL(url)
  }
  const commitClear = async () => {
    try {
      await backendLogsApi.clear(modelId)
      emptyStream('server')
      addToast?.(t('logs.cleared'), 'success')
    } catch (err) {
      addToast?.(t('logs.clearFailed', { message: err.message }), 'error')
    } finally {
      setClearedTo(null)
    }
  }

  const pick = id => patchParams(next => {
    next.delete('worker')
    next.delete('replica')
    next.delete('run')
    if (id !== null) pickCopy(copies, shown, id).forEach(w => next.append('worker', w))
  })
  const pickReplica = id => {
    const value = id === 'all' ? null : Number(id)
    if (params.has('run')) patchParams(next => next.delete('run'))
    if (onReplica) onReplica(value)
    else patchParams(next => (value === null ? next.delete('replica') : next.set('replica', String(value))))
  }

  // ---- drawing -------------------------------------------------------------
  const limited = copies.length > MAX_STREAMS
  const allPressed = picked.filter(id => copies.some(c => c.nodeId === id)).length === 0
  const wanted = model?.wanted || 0
  const hasLines = rows.some(r => r.line)
  const timeText = value => { const at = clockOf(Date.parse(value)); return at.day === clockOf(Date.now()).day ? at.time : `${at.day} ${at.time}` }
  const summary = single?.offline
    ? <StatusChip tone="idle" icon="plug-off" testId="log-state">{t('logs.state.offline')}</StatusChip>
    : single || nodeId !== undefined
    ? <StatusChip tone={TONE[single.state]} icon={STATE_ICON[single.state]} testId="log-state">{t(`logs.state.${single.state}`)}</StatusChip>
    : wanted > 0
      ? <StatusChip tone={model.failed > 0 ? 'error' : 'ok'} testId="log-state">{t('logs.loadedOn', { loaded: model.loaded, count: wanted })}</StatusChip>
      : <StatusChip tone={TONE[model?.state || 'idle']} icon={STATE_ICON[model?.state || 'idle']} testId="log-state">{t(`logs.state.${model?.state || 'idle'}`)}</StatusChip>
  const replicas = single?.replicas || NONE
  const facts = [single?.backend || model?.backend, single?.nodeId && nodeId === undefined && !many ? single.name : cluster && single?.nodeId === LOCAL && !many ? t('logs.thisServer') : ''].filter(Boolean)
  const offline = shown.filter(c => c.offline)
  // Lines from before now: of a worker that is known to be away, or that did not
  // answer this page.
  const old = shown.filter(c => streams[c.nodeId || 'server']?.readAt && !streams[c.nodeId || 'server'].live)
  const unread = !loading && lines.length === 0 && states.some(s => s && !s.read)
  // No process started, so there is no log to search: the error stands alone.
  const errorOnly = failure !== null && !loading && !running && lines.length === 0 && clearedTo === null
  const narrowed = level !== 'all' || needle !== ''
  const showAll = () => { setLevel('all'); setQuery(''); setOnlyMatches(false) }

  if (copies.length === 0) {
    return (
      <div className="lv">
        {heading && <h2 className="lv-name dk-mono">{modelId}</h2>}
        <EmptyState icon="terminal" title={t('logs.noneTitle')} body={t('logs.noneBody', { model: modelId })} testId="log-none" />
      </div>
    )
  }

  return (
    <div className="lv" data-testid="log-viewer" data-failure={failure || crashed ? true : undefined}>
      <header className="lv-head">
        <div className="lv-id">
          {heading && <h2 className="lv-name dk-mono">{modelId}</h2>}
          <div className="lv-facts">
            {summary}
            {facts.map(f => <span key={f}>{f}</span>)}
            {!loading && targets.length > 0 && !live && <span role="status">{t('logs.reconnecting')}</span>}
          </div>
        </div>
        <div className="lv-acts">
          <Button variant="ghost" size="sm" icon="copy" onClick={copyAll} disabled={!hasLines} title={t('logs.copyTitle')} className="lv-act"><span className="lv-act__label">{t('logs.copy')}</span></Button>
          <Button variant="ghost" size="sm" icon="download" onClick={download} disabled={!hasLines} title={t('logs.downloadTitle')} className="lv-act"><span className="lv-act__label">{t('logs.download')}</span></Button>
        </div>
      </header>

      {many && (
        <div className="lw" data-testid="log-workers">
          <div className="lw-chips" role="group" aria-label={t('logs.workersLabel')}>
            <button type="button" className="lw-chip" aria-pressed={allPressed} onClick={() => pick(null)}>{t('logs.allWorkers')}</button>
            {copies.map(c => {
              const on = shown.includes(c)
              return (
                <button
                  key={c.nodeId || 'server'} type="button" className="lw-chip" data-state={c.state}
                  aria-pressed={limited ? on : on && !allPressed}
                  disabled={limited && !on && shown.length >= MAX_STREAMS}
                  onClick={() => pick(c.nodeId)}
                >
                  <Icon name={c.offline ? 'plug-off' : STATE_ICON[c.state]} />
                  <span className="lw-chip__name">{nameOfCopy(c)}</span>
                  <span className="lw-chip__state">{c.offline ? t('logs.state.offline') : t(`logs.state.${c.state}`)}</span>
                </button>
              )
            })}
          </div>
          {limited && <p className="lw-note">{t('logs.limited', { shown: shown.length, total: copies.length, max: MAX_STREAMS })}</p>}
          {merged && <p className="lw-note">{t('logs.approximate')}</p>}
        </div>
      )}

      {replicas.length > 1 && (
        <Segmented
          className="lw-replicas" label={t('logs.replicas')} value={replica === null ? 'all' : String(replica)} onChange={pickReplica}
          options={[{ id: 'all', label: t('logs.allReplicas') }, ...replicas.map(n => ({ id: String(n), label: t('logs.replica', { n }) }))]}
        />
      )}

      {offline.length > 0 && (
        <EmptyState
          variant="unavailable" icon="plug-off" testId="log-offline"
          title={t('logs.offlineTitle', { count: offline.length, workers: offline.map(nameOfCopy).join(', ') })}
          body={[
            offline.length === 1 && offline[0].reportedAt ? t('logs.offlineReport', { time: timeText(offline[0].reportedAt) }) : '',
            old.length === 0 && !loading ? t('logs.offlineBody') : '',
          ].filter(Boolean).join(' ')}
          actions={offline.length === 1 && nodeId === undefined ? <Button size="sm" to={workerPath(offline[0].nodeId)}>{t('logs.failure.worker')}</Button> : null}
        />
      )}

      {old.map(c => (
        <p key={c.nodeId} className="lw-note" role="status" data-testid="log-last-known">
          {t('logs.lastKnown', { worker: nameOfCopy(c), time: timeText(streams[c.nodeId].readAt) })}
        </p>
      ))}

      {crashed && !failure && (
        <LogCrash
          key={crashed.runs[0].id} model={modelId} copy={{ ...crashed, name: nameOfCopy(crashed) }} run={crashed.runs[0]} line={crashLine}
          runsElsewhere={model.loaded > 0} onShowLine={showLine} onRetried={refresh} addToast={addToast}
        />
      )}
      {failure && (
        <LogFailure
          key={`${failure.nodeId}${failure.outcome.ended_at}`}
          model={modelId} copy={{ ...failure, name: nameOfCopy(failure) }} cluster={cluster} crash={failureCrash}
          why={why} loadedElsewhere={model.loaded > 0} silent={Boolean(failureStream?.read) && failureLines.length === 0}
          onShowLine={showLine} onRetried={() => { patchParams(next => next.delete('from')); refresh?.() }} addToast={addToast}
        />
      )}
      {failures.length > 1 && (
        <p className="lw-note">
          {t('logs.alsoFailed')}{' '}
          {failures.slice(1).map(c => <button key={c.nodeId} type="button" className="dk-link lw-also" onClick={() => patchParams(next => { next.delete('replica'); next.set('worker', c.nodeId) })}>{nameOfCopy(c)}</button>)}
        </p>
      )}

      {targets.length > 0 && !errorOnly && (
        <>
          <div className="lx-bar">
            <SearchField
              className="lx-find" value={query} onChange={search} label={t('logs.search')} testId="log-search"
              onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); step(e.shiftKey ? -1 : 1) } }}
            />
            {needle && (
              <span className="lx-hits">
                <span className="lx-hits__n" role="status">{hits.length > 0 ? t('logs.hit', { n: hitAt < 0 ? '–' : hitAt + 1, total: hits.length }) : t('logs.noHit')}</span>
                <Button variant="ghost" size="sm" icon="chevron-up" aria-label={t('logs.previous')} disabled={hits.length === 0} onClick={() => step(-1)} />
                <Button variant="ghost" size="sm" icon="chevron-down" aria-label={t('logs.next')} disabled={hits.length === 0} onClick={() => step(1)} />
              </span>
            )}
            {ended.length > 0 && (
              <span className="dk-select-wrap lx-run">
                <select className="dk-select" aria-label={t('logs.run.pick')} value={onlyRun?.id || ''} data-testid="log-run" onChange={e => { const id = e.target.value; patchParams(next => (id ? next.set('run', id) : next.delete('run'))) }}>
                  <option value="">{t('logs.run.all')}</option>
                  {ended.map(r => <option key={r.id} value={r.id}>{`${timeText(r.started_at)} · ${endingText(t, r)}`}</option>)}
                </select>
              </span>
            )}
            <Segmented
              className="lx-levels" label={t('logs.levels')} value={level} onChange={setLevel}
              options={[{ id: 'all', label: t('logs.all') }, { id: 'problems', label: t('logs.problems'), count: counts.problems }, { id: 'errors', label: t('logs.errors'), count: counts.errors }]}
            />
            <Button variant="ghost" size="sm" icon="sliders" className="lv-act lx-view" aria-expanded={options} title={t('logs.view')} onClick={() => setOptions(v => !v)}><span className="lv-act__label">{t('logs.view')}</span></Button>
            {running && !onlyRun && (
              <Button size="sm" className="lx-follow" icon={following ? 'arrow-down' : 'pause'} aria-pressed={following} onClick={() => (following ? pause() : resume())} data-testid="log-follow">
                {following ? t('logs.following') : t('logs.paused')}
              </Button>
            )}
          </div>
          {options && (
            <div className="lx-opts" data-testid="log-options">
              {[['times', times, setTimes], ['ownTimes', ownTimes, setOwnTimes], ['wrap', wrap, setWrap], ['foldLines', fold, setFold], ['only', onlyMatches, setOnlyMatches], ['streams', showStream, setShowStream]].map(([key, on, set]) => (
                <span key={key} className="lx-opt"><Switch checked={on} onChange={set} label={t(`logs.option.${key}`)} /><span aria-hidden="true">{t(`logs.option.${key}`)}</span></span>
              ))}
              {/* A worker has no route that clears its copy. */}
              {single?.nodeId === LOCAL && (
                <Button variant="ghost" size="sm" icon="trash" disabled={lines.length === 0 || clearedTo !== null} onClick={() => setClearedTo(lines.at(-1).ms)}>{t('logs.clear')}</Button>
              )}
            </div>
          )}

          {onlyRun && !loading && !unread && lines.length === 0 && <p className="lw-note" data-testid="log-run-empty">{t('logs.run.noLines')}</p>}
          {loading ? <div className="loading-center"><PageLoading /></div> : rows.length === 0 ? (
            <div className="lx-none" data-testid="log-empty">
              <p>{!narrowed ? (unread ? t('logs.unread') : onlyRun ? t('logs.run.noLines') : running ? t('logs.quiet') : t('logs.noOutput'))
                : needle && (onlyMatches || level === 'all') ? t('logs.noLineWith', { text: query.trim() })
                  : level === 'errors' ? t('logs.noErrors') : t('logs.noProblems')}</p>
              {narrowed && <Button size="sm" onClick={showAll}>{t('logs.showAll')}</Button>}
            </div>
          ) : (
            <div className="lx-frame">
              <div
                ref={box} className="lx-box" role="log" aria-live="off" aria-label={t('logs.output', { model: modelId })} tabIndex={0}
                data-wrap={wrap} data-merged={merged || undefined}
                onScroll={onScroll} onWheel={touch} onTouchMove={touch} onKeyDown={touch}
                onPointerDown={() => { input.current.held = true; const up = () => { input.current.held = false; touch(); window.removeEventListener('pointerup', up) }; window.addEventListener('pointerup', up) }}
              >
                <div ref={inner}>
                  <LogRows rows={rows} t={t} query={needle} times={times} ownTimes={ownTimes} streams={showStream} nameOf={merged ? nameOf : null} currentSeq={currentSeq} markSeq={markSeq} onLink={linkLine} onToggle={toggleFold} />
                </div>
              </div>
              {running && !onlyRun && !following && (
                <div className="lx-new">
                  <Button variant="primary" size="sm" icon="arrow-down" onClick={resume} data-testid="log-new-lines">
                    {received > pausedAt ? t('logs.newLines', { count: received - pausedAt }) : t('logs.toEnd')}
                  </Button>
                </div>
              )}
            </div>
          )}
        </>
      )}

      {clearedTo !== null && (
        <HomeUndoToast
          message={t('logs.clearing')} undoLabel={t('activity.undo')} dismissLabel={t('logs.clearNow')}
          duration={CLEAR_UNDO_MS} testId="logs-undo-toast" onUndo={() => setClearedTo(null)} onExpire={commitClear}
        />
      )}
    </div>
  )
}
