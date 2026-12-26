// The loops of a chat: a prompt the chat sends to itself again, at an interval
// or, for a self-paced loop, when the model asks. The server keeps them
// (GET /api/chats/:id/loops, and the loops field of the chat); these helpers
// shape them for the page.

// An interval as the server writes it: digits and s, m or h, one or more
// times (30s, 5m, 1h30m). The first word of "/loop 5m check" is one; the first
// word of "/loop check the build" is not, so that loop is self-paced.
const INTERVAL = /^(?:\d+[smh])+$/

export function looksLikeInterval(word) {
  return typeof word === 'string' && INTERVAL.test(word)
}

// parseLoopCommand reads what follows "/loop":
//   ""                    { kind: 'usage' }
//   "list"                { kind: 'list' }
//   "stop" / "stop <id>"  { kind: 'stop', id }   (id is '' for every loop)
//   "5m <prompt>"         { kind: 'start', interval: '5m', prompt }
//   "<prompt>"            { kind: 'start', interval: '', prompt }  self-paced
//   "5m"                  { kind: 'usage' }      an interval with no prompt
export function parseLoopCommand(rest) {
  const text = String(rest || '').trim()
  if (!text) return { kind: 'usage' }
  const [first, ...more] = text.split(/\s+/)
  const after = text.slice(first.length).trim()
  if (first === 'list' && more.length === 0) return { kind: 'list' }
  if (first === 'stop' && more.length <= 1) return { kind: 'stop', id: more[0] || '' }
  if (looksLikeInterval(first)) {
    if (!after) return { kind: 'usage' }
    return { kind: 'start', interval: first, prompt: after }
  }
  return { kind: 'start', interval: '', prompt: text }
}

// findLoop finds a loop by its full ID or by the start of it, as /loop list
// shows it. It answers null when no loop or more than one loop matches.
export function findLoop(loops, ref) {
  const id = String(ref || '').trim()
  if (!id) return null
  const exact = loops.find(l => l.id === id)
  if (exact) return exact
  const hits = loops.filter(l => l.id.startsWith(id))
  return hits.length === 1 ? hits[0] : null
}

// shortId is the start of a loop ID that /loop list shows and /loop stop takes.
export function shortId(id) {
  return String(id || '').slice(0, 6)
}

// intervalParts splits a number of seconds into one unit: hours when it is
// whole hours, else minutes when it is whole minutes, else seconds.
export function intervalParts(seconds) {
  const s = Math.max(0, Math.round(Number(seconds) || 0))
  if (s > 0 && s % 3600 === 0) return { unit: 'hours', count: s / 3600 }
  if (s > 0 && s % 60 === 0) return { unit: 'minutes', count: s / 60 }
  return { unit: 'seconds', count: s }
}

// loopEvery writes an interval for a sentence ("5 minutes") or, short, for a
// chip ("5 min"), with the chats translations.
export function loopEvery(t, seconds, short = false) {
  const { unit, count } = intervalParts(seconds)
  return t(`loops.${short ? 'unitShort' : 'unit'}.${unit}`, { count })
}

// reportLine says where a loop reports and when, in the names the owner gave
// to the connection and the channel (the ids when a name is gone): "Reports
// when done: General · Team chat". It is empty for a loop that reports nowhere,
// which is every loop the model did not give a report.
export function reportLine(t, loop) {
  const r = loop && loop.report
  if (!r || (r.mode !== 'on_done' && r.mode !== 'on_problem')) return ''
  return t(`loops.report.${r.mode}`, { channel: r.channel_label || r.channel, connection: r.connection_name || r.connection })
}

export function pendingLoops(loops) {
  return (Array.isArray(loops) ? loops : []).filter(l => l.state === 'pending')
}

// --- Waits ------------------------------------------------------------------
// A wait is a loop whose check is code: the server polls a source and wakes
// the model once. The server sends it as kind "wait" with a watch object
// (core/schema/chats.go, ChatsWait); these helpers turn that into the lines
// the page shows. They are pure, with the clock passed in, so tests can fix it.

export function isWait(loop) {
  return !!loop && loop.kind === 'wait' && !!loop.watch
}

// A span of time for a sentence: "45 s", "12 min", "1 h 20 min".
export function spanText(t, ms) {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return t('loops.unitShort.seconds', { count: s })
  if (s < 3600) return t('loops.unitShort.minutes', { count: Math.round(s / 60) })
  const h = Math.floor(s / 3600)
  const m = Math.round((s % 3600) / 60)
  const hours = t('loops.unitShort.hours', { count: h })
  return m > 0 ? `${hours} ${t('loops.unitShort.minutes', { count: m })}` : hours
}

function ago(t, iso, now) {
  const at = Date.parse(iso)
  if (Number.isNaN(at)) return ''
  if (now - at < 5000) return t('loops.wait.justNow')
  return t('loops.wait.ago', { span: spanText(t, now - at) })
}

function inSpan(t, when, now) {
  const at = typeof when === 'number' ? when : Date.parse(when)
  if (Number.isNaN(at)) return ''
  if (at - now < 1000) return t('loops.wait.now')
  return t('loops.wait.in', { span: spanText(t, at - now) })
}

// The time of day in the language of the page, kept on one line: "10:12 PM" must not break before "PM".
export function hhmm(iso, lang) {
  const d = new Date(iso || NaN)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleTimeString(lang || [], { hour: '2-digit', minute: '2-digit' }).replace(/\s/g, '\u00a0')
}

// The kinds of source that have words of their own; the rest is a tool.
function sourceKind(w) {
  return ['url', 'script', 'job', 'agent'].includes(w.source_kind) ? w.source_kind : 'tool'
}

// What a wait is called: the line the model gave, or what kind of thing it
// waits for. The name of a tool is a detail, so it is never here.
export function waitName(t, w) {
  return w.reason || t(`loops.tray.name.${sourceKind(w)}`)
}

// The condition in the language of the page. The server sends the mode and its
// arguments; its own sentence is English and stands in only for a condition
// this page does not know, or one an older server sent without its arguments.
export function untilText(t, w) {
  const key = {
    change: 'change', match: w.pattern && 'match', json_equals: w.field && 'equals', exit_zero: 'exitZero',
    all: w.field && w.values?.length > 0 && (w.selected ? 'allSelected' : 'all'),
    exit: w.source_kind === 'agent' ? 'agentExit' : 'jobExit',
    stall: w.idle_seconds > 0 && (w.source_kind === 'agent' ? 'agentStall' : 'jobStall'),
  }[w.mode]
  if (!key) return t('loops.wait.until', { condition: w.condition })
  return t(`loops.tray.until.${key}`, { pattern: w.pattern, field: w.field, value: w.mode === 'all' ? w.values.join(' / ') : w.equals, span: spanText(t, (w.idle_seconds || 0) * 1000) })
}

// The first check of a wait for a change only reads what the later ones are
// compared with, so it is never "no change".
function outcomeText(t, w) {
  if (!w.outcome) return ''
  const first = w.outcome === 'unchanged' && w.mode === 'change' && w.checks === 1
  return t(`loops.wait.outcome.${first ? 'baseline' : w.outcome}`)
}

function progressOf(w) {
  return w.total > 0 ? { done: Math.min(w.matched || 0, w.total), total: w.total } : null
}

const FAILED_ENDS = ['source_failing', 'condition_not_met']

// waitView describes a wait for the page:
//   phase     waiting | waking | paused | ended | pending
//   tone      run (accent), warn (amber), error (red), ok (green), idle (grey)
//   icon      kit icon name; `meta` says the same in words
//   title     what it waits for, the same in every phase
//   state     how it stands, in words; empty while it simply waits
//   meta      the short line under the title
//   progress  { done, total } when the server counts items, else null
//   facts     [{ key, text }] lines, in order: source, until, checked, error, deadline
export function waitView(t, loop, now = Date.now(), lang) {
  const w = loop.watch
  const phase = w.phase || 'waiting'
  const source = t('loops.wait.watching', { source: t(`loops.wait.sources.${sourceKind(w)}`, { name: w.source }) })
  const every = loop.interval_seconds > 0 ? t('loops.chip.every', { every: loopEvery(t, loop.interval_seconds, true) }) : ''
  const facts = [
    { key: 'source', text: [source, every].filter(Boolean).join(' · ') },
    { key: 'until', text: untilText(t, w) },
  ]
  const checks = w.checks || 0
  const progress = progressOf(w)
  const counted = progress ? t('loops.wait.progress', { matched: progress.done, total: progress.total }) : ''
  if (checks === 0) {
    facts.push({ key: 'checked', text: t('loops.wait.notChecked') })
  } else {
    const head = w.last_check
      ? t('loops.wait.checkedAgo', { count: checks, ago: ago(t, w.last_check, now) })
      : t('loops.wait.checked', { count: checks })
    facts.push({ key: 'checked', text: [head, counted || outcomeText(t, w)].filter(Boolean).join(' · ') })
  }
  const streak = (w.errors || 0) > 0 && phase !== 'ended'
  if (streak) {
    const key = w.last_error ? 'errorStreakMsg' : 'errorStreak'
    facts.push({ key: 'error', text: t(`loops.wait.${key}`, { count: w.errors, max: w.max_errors, message: w.last_error }) })
  } else if (phase === 'ended' && w.last_error && w.end !== 'condition_met') {
    facts.push({ key: 'error', text: t('loops.wait.lastError', { message: w.last_error }) })
  }
  if ((phase === 'waiting' || phase === 'paused') && w.deadline) {
    facts.push({ key: 'deadline', text: t('loops.wait.deadline', { time: hhmm(w.deadline, lang), when: inSpan(t, w.deadline, now) }) })
  }

  let tone; let icon; let state = ''; let meta
  if (phase === 'ended') {
    switch (w.end) {
      case 'condition_met': state = t('loops.wait.end.met'); tone = 'ok'; icon = 'check-circle'; break
      case 'source_failing':
        // A job that is gone is not a source that failed to answer.
        state = w.source_kind === 'job' ? t('loops.wait.end.jobGone') : t('loops.wait.end.failing', { count: w.max_errors || w.errors })
        tone = 'error'; icon = 'close-circle'; break
      case 'timed_out': state = t('loops.wait.end.timedOut'); tone = 'warn'; icon = 'warning'; break
      case 'condition_not_met': state = t('loops.wait.end.notMet'); tone = 'error'; icon = 'warning'; break
      default: state = t('loops.wait.end.stopped'); tone = 'idle'; icon = 'stop'
    }
    meta = [state, hhmm(w.last_check, lang)]
  } else if (phase === 'waking') {
    const key = { condition_met: 'met', source_failing: 'failing', timed_out: 'timedOut', condition_not_met: 'notMet' }[w.end] || 'met'
    state = t(`loops.wait.waking.${key}`)
    tone = key === 'met' ? 'ok' : (key === 'timedOut' ? 'warn' : 'error')
    icon = 'clock'
    meta = [state]
  } else if (phase === 'paused') {
    state = t('loops.wait.paused'); tone = 'warn'; icon = 'pause'
    meta = [state, counted]
  } else {
    // A wait that the model armed again after a failure stays marked: until a
    // check of the source works, or, when an item failed, until it ends.
    const last = (w.earlier || []).at(-1)
    const retried = !!last && FAILED_ENDS.includes(last.end) && (last.end === 'condition_not_met' || checks === 0 || w.outcome === 'error')
    tone = retried ? 'error' : (streak ? 'warn' : 'run')
    icon = retried || streak ? 'warning' : 'hourglass'
    if (retried) state = [t(`loops.wait.endShort.${last.end}`), t('loops.tray.again', { time: hhmm(last.at, lang) })].join(' · ')
    else if (streak) state = t('loops.wait.errorStreak', { count: w.errors, max: w.max_errors })
    meta = [
      state,
      counted || (state ? '' : (checks === 0 ? t('loops.wait.notChecked') : t('loops.wait.checked', { count: checks }))),
      !retried && w.next_check ? t('loops.tray.next', { when: inSpan(t, w.next_check, now) }) : '',
    ]
  }
  return { phase, tone, icon, title: waitName(t, w), state, meta: meta.filter(Boolean).join(' · '), progress, facts, end: w.end || '' }
}

// loopView describes a loop that is not a wait, with the same fields. A loop
// has no condition: its title is what it repeats.
export function loopView(t, loop, lang) {
  const every = loop.interval_seconds > 0 ? t('loops.chip.every', { every: loopEvery(t, loop.interval_seconds, true) }) : t('loops.chip.selfPaced')
  const runs = loop.runs > 0 ? t('loops.chip.run', { count: loop.runs }) : ''
  const facts = []
  const report = reportLine(t, loop)
  let tone = 'run'; let icon = 'repeat'; let state = ''; let meta
  if (loop.state === 'ended') {
    tone = 'idle'; state = loop.reason || t('loops.chip.ended')
    meta = [state]
  } else if (loop.state === 'paused') {
    // Failed runs in a row paused it; without any, the person did.
    tone = loop.failures > 0 ? 'error' : 'warn'
    icon = loop.failures > 0 ? 'warning' : 'pause'
    state = loop.reason || t('loops.chip.paused')
    meta = [every, state]
  } else {
    meta = [every, runs, loop.running ? t('loops.chip.running') : (loop.next ? t('loops.chip.next', { time: hhmm(loop.next, lang) }) : '')]
    if (loop.reason) facts.push({ key: 'why', text: loop.reason })
    else if (loop.wait) facts.push({ key: 'why', text: t('loops.chip.wait', { wait: loop.wait }) })
  }
  if (loop.state !== 'active') facts.push({ key: 'pace', text: [every, runs].filter(Boolean).join(' · ') })
  if (report) facts.push({ key: 'report', text: report })
  return { tone, icon, title: loop.prompt, state, meta: meta.filter(Boolean).join(' · '), progress: null, facts }
}

// A short line for a list: a looping sub-agent's row, the answer to /loop list.
export function loopSummary(t, loop, now = Date.now(), withPhase = true) {
  if (isWait(loop)) {
    const w = loop.watch
    const parts = withPhase ? [t(`loops.wait.phase.${w.phase || 'waiting'}`)] : []
    if (w.phase === 'waiting' && w.next_check) parts.push(t('loops.wait.next', { when: inSpan(t, w.next_check, now) }))
    if (w.phase === 'ended' && w.end) parts.push(t(`loops.wait.endShort.${w.end}`))
    return parts.join(' · ')
  }
  const parts = [loop.interval_seconds > 0 ? t('loops.chip.every', { every: loopEvery(t, loop.interval_seconds, true) }) : t('loops.chip.selfPaced')]
  if (loop.runs > 0) parts.push(t('loops.chip.run', { count: loop.runs }))
  if (loop.state === 'paused') parts.push(t('loops.chip.paused'))
  return parts.join(' · ')
}

// --- Background jobs ----------------------------------------------------------
// A job is a command the model started with the job tool and left running. The
// server sends them as `jobs` next to the loops (core/schema/chats.go,
// ChatsJob): id, label, state, end reason, exit status, times, never the
// command. Like waitView, jobView is pure, with the clock passed in.

// A running job that wrote nothing for this long is shown as stalled. It is
// the default `idle` of a stall wait (10 minutes).
export const JOB_STALL_MS = 600000

function jobAge(iso, now) {
  const at = Date.parse(iso)
  return Number.isNaN(at) ? 0 : Math.max(0, now - at)
}

// jobView describes a job for the page:
//   kind    running | stalled | ending | starting | ok | failed | killed | stopped | lost | ended
//   tone    run, warn, error, ok, idle (the same tones as a wait)
//   icon    kit icon name
//   title   the label the model gave, or the id
//   status  one phrase for the state, in words, never colour alone
//   meta    the short line under the title: the state and the time
//   facts   [{ key, text }]: where, run time, last output or size
//   live    true while the process may still run (it can be stopped)
export function jobView(t, job, now = Date.now()) {
  const title = job.label || job.id
  const where = t(job.provider && job.provider !== 'builtin' ? 'loops.job.where.sandbox' : 'loops.job.where.machine')
  const facts = [{ key: 'where', text: where }]
  const started = Date.parse(job.started)
  const ended = job.ended ? Date.parse(job.ended) : NaN
  let kind; let tone; let icon; let status
  const live = ['starting', 'running', 'ending'].includes(job.state)
  if (live) {
    // The node gives the last output whenever it answers (the start counts
    // as the first output). Without it the server could not ask the node, so
    // how long the job has been quiet is not known: never call it stalled.
    const quiet = job.last_output ? jobAge(job.last_output, now) : 0
    if (job.state === 'starting') { kind = 'starting'; tone = 'run'; icon = 'terminal'; status = t('loops.job.status.starting') }
    else if (job.state === 'ending') { kind = 'ending'; tone = 'warn'; icon = 'stop'; status = t('loops.job.status.ending') }
    else if (quiet >= JOB_STALL_MS) {
      kind = 'stalled'; tone = 'warn'; icon = 'clock'
      status = t('loops.job.status.stalled', { span: spanText(t, quiet) })
    } else { kind = 'running'; tone = 'run'; icon = 'terminal'; status = t('loops.job.status.running') }
    if (!Number.isNaN(started)) facts.push({ key: 'time', text: t('loops.job.runTime', { span: spanText(t, now - started) }) })
    if (job.last_output && kind !== 'stalled') {
      facts.push({ key: 'output', text: t('loops.job.lastOutput', { ago: spanText(t, jobAge(job.last_output, now)) }) })
    }
  } else {
    const span = !Number.isNaN(started) && !Number.isNaN(ended) ? spanText(t, ended - started) : ''
    if (job.state === 'lost') { kind = 'lost'; tone = 'warn'; icon = 'plug-off'; status = t('loops.job.status.lost') }
    else if (job.state === 'failed') { kind = 'failed'; tone = 'error'; icon = 'close-circle'; status = t('loops.job.status.notStarted') }
    else if (job.end === 'stopped') { kind = 'stopped'; tone = 'idle'; icon = 'stop'; status = t('loops.job.status.stopped') }
    else if (job.state === 'killed' || job.end === 'killed') { kind = 'killed'; tone = 'idle'; icon = 'stop'; status = t('loops.job.status.killed') }
    else if (job.end && job.end !== 'exit') {
      kind = 'ended'; tone = 'idle'; icon = 'stop'
      status = t(`loops.job.end.${job.end}`, { defaultValue: t('loops.job.status.ended') })
    } else if (job.exit === 0) { kind = 'ok'; tone = 'ok'; icon = 'check-circle'; status = t('loops.job.status.exitedOk') }
    else {
      kind = 'failed'; tone = 'error'; icon = 'close-circle'
      status = job.exit > 0 ? t('loops.job.status.exitedCode', { code: job.exit }) : t('loops.job.status.exitedUnknown')
    }
    if (span) facts.push({ key: 'time', text: t('loops.job.ranFor', { span }) })
    if (!Number.isNaN(ended)) facts.push({ key: 'ended', text: t('loops.job.endedAgo', { ago: spanText(t, now - ended) }) })
  }
  if (job.agent) facts.push({ key: 'agent', text: t('loops.job.byAgent') })
  const time = facts.find(f => f.key === 'time')?.text || ''
  // "running 4 min" says the state too.
  const meta = kind === 'running' && time ? time : [status, kind === 'ending' ? '' : time].filter(Boolean).join(' · ')
  return { kind, tone, icon, title, status, state: kind === 'running' ? '' : status, meta, progress: null, facts, live }
}

// The jobs that still run, apart from the finished ones, newest first. The
// server already sorts them this way.
export function splitJobs(jobs) {
  const list = Array.isArray(jobs) ? jobs : []
  const live = list.filter(j => ['starting', 'running', 'ending'].includes(j.state))
  return { live, done: list.filter(j => !live.includes(j)) }
}

// --- The tray -----------------------------------------------------------------
// One card above the message box holds everything that goes on by itself: a row
// for each wait, loop and job, and one line of history.

// Failures first, then what needs a look, then what runs, then what is over.
const TONE_ORDER = { error: 0, warn: 1, ok: 2, run: 2, idle: 3 }

// trayView sorts what a chat has into the rows and the history of the tray.
//   pending    loops that wait for a yes, with their own buttons
//   rows       [{ key, kind: wait | loop | job, item, view, live }]
//   live       how many rows go on
//   attention  how many rows failed or wait for the person
//   next       when the next check or run is due, in ms, or null
//   waits      the waits that Stop all ends
//   history    [{ key, at, title, text, tone, icon, item }], newest first; item
//              is set on an ended wait or loop, which can be cleared
//   checks     how many checks the earlier rounds made
//   finished   how many ended waits, loops and jobs the history holds
//
// A failure keeps its row until the person puts it away. Of the other ended
// ones only the last has a row, and only when nothing goes on any more.
// `seen` holds the ids of failed jobs that the person put away: the server
// keeps a job for a while and has no way to remove it.
export function trayView(t, loops, jobs, now = Date.now(), seen = new Set(), lang) {
  const list = Array.isArray(loops) ? loops : []
  const rowOf = l => ({ key: l.id, kind: isWait(l) ? 'wait' : 'loop', item: l, live: l.state !== 'ended', view: isWait(l) ? waitView(t, l, now, lang) : loopView(t, l, lang) })
  const all = list.filter(l => l.state !== 'pending').map(rowOf)
  const split = splitJobs(jobs)
  const jobRow = (j, live) => ({ key: j.id, kind: 'job', item: j, live, view: jobView(t, j, now) })
  const pending = pendingLoops(list)

  const rows = [...all.filter(r => r.live), ...split.live.map(j => jobRow(j, true))]
  const live = rows.length + pending.length
  const past = []
  for (const r of [...all.filter(r => !r.live), ...split.done.map(j => jobRow(j, false))]) {
    const failed = r.view.tone === 'error' || (r.kind === 'wait' && r.view.tone === 'warn')
    ;(failed && !seen.has(r.key) ? rows : past).push(r)
  }
  if (rows.length === 0 && pending.length === 0) {
    const last = past.filter(r => r.kind !== 'job').sort((a, b) => endedAt(b) - endedAt(a))[0]
    if (last) { rows.push(last); past.splice(past.indexOf(last), 1) }
  }
  rows.sort((a, b) => TONE_ORDER[a.view.tone] - TONE_ORDER[b.view.tone]) // a stable sort

  const history = past.map(r => ({
    key: r.key, at: endedAt(r), title: r.view.title, tone: r.view.tone, icon: r.view.icon, item: r.kind === 'job' ? null : r.item,
    text: r.kind === 'job' ? [r.view.status, r.view.facts.find(f => f.key === 'time')?.text].filter(Boolean).join(' · ') : r.view.state,
  }))
  let checks = 0
  for (const r of all) {
    if (r.kind !== 'wait') continue
    const w = r.item.watch
    checks += w.earlier_checks || 0
    ;(w.earlier || []).forEach((e, i) => history.push({
      key: `${r.key}:${i}`, at: Date.parse(e.at) || 0, title: r.view.title, ...roundLook(e.end), item: null,
      text: [t('loops.wait.checked', { count: e.checks }), t(`loops.wait.endShort.${e.end || 'stopped'}`)].join(' · '),
    }))
  }
  history.sort((a, b) => b.at - a.at)

  const due = rows.filter(r => r.live).map(r => Date.parse(r.kind === 'wait' ? r.item.watch.next_check : r.item.next)).filter(n => !Number.isNaN(n))
  return {
    pending, rows, live, history, checks, finished: past.length,
    attention: pending.length + rows.filter(r => r.view.tone === 'error' || (!r.live && r.view.tone === 'warn')).length,
    next: due.length > 0 ? Math.min(...due) : null,
    waits: rows.filter(r => r.live && r.kind === 'wait').map(r => r.item),
  }
}

function endedAt(r) {
  const at = { wait: r.item.watch?.last_check, loop: r.item.last_run, job: r.item.ended }[r.kind]
  return Date.parse(at || r.item.created) || 0
}

function roundLook(end) {
  if (end === 'condition_met') return { tone: 'ok', icon: 'check-circle' }
  if (FAILED_ENDS.includes(end)) return { tone: 'error', icon: 'warning' }
  return { tone: 'warn', icon: 'clock' }
}

// The line under the head of the tray: how much goes on, what to look at, and,
// while the tray is closed, when the next check or run is due.
export function trayNote(t, v, open, now = Date.now()) {
  return [
    v.live > 0 ? t('loops.tray.count', { count: v.live }) : '',
    v.attention > 0 ? t('loops.tray.attention', { count: v.attention }) : '',
    !open && v.next !== null ? t('loops.tray.soon', { when: inSpan(t, v.next, now) }) : '',
  ].filter(Boolean).join(' · ')
}

// The one line of the history: "6 earlier checks · 2 finished".
export function historyNote(t, v) {
  return [
    v.checks > 0 ? t('loops.tray.earlier', { count: v.checks }) : '',
    v.finished > 0 ? t('loops.tray.finished', { count: v.finished }) : '',
  ].filter(Boolean).join(' · ')
}

// --- The wake-up of a wait in the transcript -----------------------------------

// wakeOf says how the wait ended that sent a message: { end, checks, reason },
// or null for any other message. A line stored before the server marked wake-ups
// has only its text, whose first line is one of a few sentences of the server.
export function wakeOf(msg) {
  if (!msg?.loop) return null
  if (msg.loop.wait) return { end: msg.loop.wait.end || '', checks: msg.loop.wait.checks || 0, reason: msg.loop.wait.reason || '' }
  const line = String(msg.text || '').split('\n', 1)[0]
  if (!line.startsWith('[Wait ended')) return null
  const checks = Number(/after (\d+) checks/.exec(line)?.[1] || 0)
  let end = 'condition_met'
  if (line.includes('it ran out')) end = 'timed_out'
  else if (/\bNOT\b/.test(line)) end = 'source_failing'
  return { end, checks, reason: '' }
}

// The look and the words of a wake-up, on one line.
export function wakeView(t, wake, at, lang) {
  const { tone, icon } = wake.end === 'timed_out' ? { tone: 'warn', icon: 'clock' } : roundLook(wake.end)
  return { tone, icon, time: at ? hhmm(at, lang) : '', text: [t(`loops.wait.endShort.${wake.end || 'stopped'}`), wake.reason].filter(Boolean).join(' · ') }
}
