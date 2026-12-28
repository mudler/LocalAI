// The model behind the log viewer: what one line of a backend is (level,
// shape), and which rows a list of lines becomes. No React and no words here.
//
// A line from the server is { timestamp, stream, text }. The stream says
// nothing about how serious a line is: llama.cpp and Python write everything to
// stderr. The level comes from the text.

// What the server stores in place of the output of a zero-retention request.
export const HIDDEN_LINE = '[redacted: zero-retention request in progress]'

const ANSI = /\x1b\[[0-9;?]*[A-Za-z]/g
// llama.cpp: "0.00.009.511 E gguf_init_from_file: ...", uptime then level.
const LLAMA = /^\d+(?:\.\d+){2,3} ([IWED]) ?/
// A level tag that a logger writes first: "[ERROR] ", "[INFO ] " (the Go
// backends over ggml), "WARNING 12-25 10:00:00", "ERROR:root:" (Python), or
// "Dec 25 22:44:57 INFO  " (LocalAI's own logger).
const TAG = /^(?:\w{3} +\d+ \d\d:\d\d:\d\d )?\[?(DEBUG|INFO|NOTICE|WARN|WARNING|ERROR|CRITICAL|FATAL)\s*(?:\]|:|\s)/
// Python's dated format: "2026-01-02 10:00:00,123 - name - ERROR - ...".
const DATED = /^\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d\S*\s+(?:- .{0,60}? - |\[?)(DEBUG|INFO|WARN|WARNING|ERROR|CRITICAL|FATAL)\b/
// The gRPC and absl libraries: "W0000 00:00:1798242110.589805 3578282 file.cc:230] ...".
const GLOG = /^([IWEF])\d{4} \d\d:\d\d:\d+\.\d+ +\d+ (?=\S+:\d+\] )/
// The start script of a backend prints each command it runs ("+ exec ...").
const TRACE = /^\++ \S/
// absl prints this before its first line in every process. It warns of nothing.
const ABSL_NOTE = /^WARNING: All log messages before absl::InitializeLog/
const LEVELS = { E: 'error', F: 'error', ERROR: 'error', CRITICAL: 'error', FATAL: 'error', W: 'warn', WARN: 'warn', WARNING: 'warn' }

// Only for a line that names no level. "0 errors" and "error = 0" are counts.
const ERROR_WORDS = /\berror(?!s?\s*(?:[=:]\s*)?(?:0\b|none\b|null\b))\b|\w(?:Error|Exception)\b|\bfailed\b|\bfailure\b|\bcannot\b|\bcould not\b|\bunable to\b|\bexception\b|^Traceback|\bout of memory\b|^panic:|\bfatal\b|segmentation fault|core dumped|terminate called|GGML_ASSERT/i
const WARN_WORDS = /\bwarn(?:ing)?\b|\w(?:Warning)\b|\bdeprecated\b|\bfalling back\b/i

export const stripAnsi = text => String(text ?? '').replace(ANSI, '')

export function levelOf(text) {
  if (text === HIDDEN_LINE) return 'hidden'
  if (TRACE.test(text) || ABSL_NOTE.test(text)) return ''
  const named = LLAMA.exec(text) || GLOG.exec(text) || TAG.exec(text) || DATED.exec(text)
  if (named) return LEVELS[named[1]] || ''
  if (ERROR_WORDS.test(text) && !/\b0 errors?\b/i.test(text)) return 'error'
  return WARN_WORDS.test(text) ? 'warn' : ''
}

const body = text => text.replace(LLAMA, '').replace(GLOG, '')

// The time that a backend puts in front of its own lines. The viewer has a time
// for each line, so it leaves this one out. The level letter goes with it: the
// row shows the level.
const OWN_TIME = [LLAMA, GLOG, /^\w{3} +\d+ \d\d:\d\d:\d\d /, /^\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d\S*\s+(?:- )?/]
export function withoutTime(text) {
  const own = OWN_TIME.find(re => re.test(text))
  return own ? text.replace(own, '') : text
}

// Lines with the same shape differ only in their numbers.
export function shapeOf(text) {
  const rest = body(text)
  if (/^llama_model_loader: - kv\b/.test(rest)) return 'kv'
  return rest.replace(/0x[0-9a-f]+/gi, '#').replace(/\d+(?:\.\d+)*/g, '#').replace(/\s+/g, ' ').trim()
}

// The part of the program that prints: "print_info", "slot print_timing".
export function sourceOf(text) {
  if (GLOG.test(text)) return 'grpc'
  // A request that is printed as JSON, one field on each line.
  if (/^\s*(?:"[\w.-]+":|[{}[\]],?$)/.test(text)) return '{}'
  const m = /^(?:\[\w+\s*\] )?((?:[a-z]{3,4}\s+)?[A-Za-z_][\w().~]*):\s/.exec(body(text))
  return m ? m[1].replace(/\s+/g, ' ') : ''
}

// The parts of a time, always as wide as each other, so the column lines up.
const pad = (n, width = 2) => String(n).padStart(width, '0')
export function clockOf(ms) {
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return { day: '', time: '--:--:--', ms: '---' }
  return {
    day: `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`,
    time: `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`,
    ms: pad(d.getMilliseconds(), 3),
  }
}

// One line as the viewer uses it. `seq` is unique in the page, `source` is the
// key of the worker (or of this server) that printed it. `text` is the line as
// it was printed and `short` is without the backend's own time.
export function prepareLine(line, seq, source) {
  const text = stripAnsi(line?.text)
  return { seq, source, timestamp: line?.timestamp || '', ms: Date.parse(line?.timestamp), stream: line?.stream === 'stderr' ? 'stderr' : 'stdout', text, short: withoutTime(text), level: levelOf(text), run: line?.run || '' }
}

// The lines of several workers in one list. The sort is stable: the lines of
// one worker keep their order even when its clock stands still.
export function mergeLines(lists) {
  const some = lists.filter(l => l.length > 0)
  return some.length < 2 ? (some[0] || []) : some.flat().sort((a, b) => a.ms - b.ms)
}

const passes = (level, filter) => filter === 'all' || level === 'error' || (filter === 'problems' && level === 'warn')

// What the row of a line shows, and so what the search looks at.
export const shownText = (line, ownTimes) => (ownTimes ? line.text : line.short)

export function filterLines(lines, { level = 'all', query = '', onlyMatches = false, ownTimes = false } = {}) {
  const q = query.trim().toLowerCase()
  return lines.filter(l => passes(l.level, level) && (!onlyMatches || !q || shownText(l, ownTimes).toLowerCase().includes(q)))
}

const SAME = 3 // lines of one shape that become one row
const BLOCK = 5 // lines of one source that become one row
const LOOK_AHEAD = 60 // lines of other workers between two lines of one run
const STREAM_GAP = 25 // the same, for the other stream of one process

// The end (exclusive) of the run that starts at `i`, and what it is.
function runAt(list, i) {
  const first = list[i]
  if (TRACE.test(first.text)) {
    // What the commands of the script print stands between them.
    let end = i + 1
    for (let j = end; j < list.length && j - end < 3 && !list[j].level; j++) if (TRACE.test(list[j].text)) end = j + 1
    if (end - i >= SAME) return { end, kind: 'script' }
  }
  const shape = shapeOf(first.text)
  let j = i + 1
  while (j < list.length && list[j].level === first.level && shapeOf(list[j].text) === shape) j++
  if (j - i >= SAME && shape) return { end: j, kind: shape === 'kv' ? 'metadata' : first.level === 'hidden' ? 'hidden' : 'same' }
  const from = first.level || shape === 'kv' ? '' : sourceOf(first.text)
  if (from) {
    j = i + 1
    while (j < list.length && !list[j].level && sourceOf(list[j].text) === from && shapeOf(list[j].text) !== 'kv') j++
    if (j - i >= BLOCK) return { end: j, kind: 'block' }
  }
  return { end: i + 1, kind: '' }
}

// Workers print at the same time, and so do stdout and stderr of one process,
// so the lines of one run are not next to each other. The runs are found for
// each worker and stream, and each one is drawn at its first line. A run ends
// where the others printed a lot, so a fold never hides that much time.
function runsOf(lines, gap) {
  const bySource = new Map()
  lines.forEach((line, i) => {
    const key = `${line.source}\n${line.stream}\n${line.run || ''}`
    if (!bySource.has(key)) bySource.set(key, [])
    bySource.get(key).push([line, i])
  })
  const out = []
  for (const entries of bySource.values()) {
    for (let from = 0; from < entries.length;) {
      let to = from + 1
      while (to < entries.length && entries[to][1] - entries[to - 1][1] <= gap) to++
      let at = from
      for (const run of plainRuns(entries.slice(from, to).map(e => e[0]))) {
        out.push([entries[at][1], run])
        at += run.lines.length
      }
      from = to
    }
  }
  return out.sort((a, b) => a[0] - b[0]).map(e => e[1])
}

function plainRuns(lines) {
  const out = []
  for (let i = 0; i < lines.length;) {
    const { end, kind } = runAt(lines, i)
    out.push({ kind, lines: lines.slice(i, end) })
    i = end
  }
  return out
}

// A longer line starts with this much of its text. A backend can print its whole
// configuration as one line, which would push the rest of the log out of view.
const LONG = 600
export const CUT = 240

// The rows to draw:
//   { type: 'day', key, day }                      the date changes here
//   { type: 'line', key, line, inFold, long, open } `long` when it is cut until it is open
//   { type: 'event', key, event }                   a process started or ended (runEvents)
//   { type: 'fold', key, kind, lines, line, open } a run of similar lines; `line` is the one to show
// and `hits` (the lines with the searched text) and `counts`.
//
//   open   Set of the fold keys that are open
//   mark   seq of the linked line, never hidden in a fold
//   ownTimes  show the time that the backend prints itself
//   events    the starts and ends of the processes, by time
export function buildRows(lines, { level = 'all', query = '', onlyMatches = false, fold = true, merged = false, open = new Set(), mark = null, ownTimes = false, events = [], today = clockOf(Date.now()).day } = {}) {
  const q = query.trim().toLowerCase()
  const counts = { all: lines.length, problems: 0, errors: 0 }
  for (const l of lines) {
    if (l.level === 'error') { counts.errors++; counts.problems++ } else if (l.level === 'warn') counts.problems++
  }
  const list = filterLines(lines, { level, query, onlyMatches, ownTimes })
  const isHit = l => q !== '' && shownText(l, ownTimes).toLowerCase().includes(q)
  // A narrowed list shows each line that was asked for.
  const folding = fold && level === 'all' && !(onlyMatches && q)
  // llama.cpp prints empty lines as space. A folded log does without them.
  const runs = !folding ? list.map(l => ({ kind: '', lines: [l] }))
    : runsOf(list.filter(l => shownText(l, ownTimes).trim() !== '' || l.seq === mark), merged ? LOOK_AHEAD : STREAM_GAP)

  const rows = []
  const hits = []
  let day = today
  const lineRow = (line, inFold) => {
    const key = `l${line.seq}`
    // A problem, a hit and the linked line are read in full.
    const long = folding && !line.level && line.seq !== mark && !isHit(line) && shownText(line, ownTimes).length > LONG
    return { type: 'line', key, line, ...(inFold && { inFold }), ...(long && { long, open: open.has(key) }) }
  }
  const add = (line, row) => {
    const next = Number.isNaN(line.ms) ? day : clockOf(line.ms).day
    // The first day is named only when it is not today.
    if (next !== day) { rows.push({ type: 'day', key: `d${line.seq ?? line.key}`, day: next }); day = next }
    rows.push(row)
  }
  // A narrowed list keeps the crashes, and a list of matches has no events.
  const shownEvents = onlyMatches && q ? [] : events.filter(e => level === 'all' || (e.kind === 'end' && e.run.status === 'crashed'))
  let nextEvent = 0
  // A start at the same time as a line stands before it, an end after it.
  const addEvents = until => {
    for (; nextEvent < shownEvents.length; nextEvent++) {
      const e = shownEvents[nextEvent]
      if (!(e.kind === 'start' ? e.ms <= until : e.ms < until)) return
      add(e, { type: 'event', key: e.key, event: e })
    }
  }
  for (const run of runs) {
    addEvents(run.lines[0].ms)
    if (run.kind && !run.lines.some(l => isHit(l) || l.seq === mark)) {
      const key = `f${run.lines[0].seq}`
      const isOpen = run.kind !== 'hidden' && open.has(key)
      add(run.lines[0], { type: 'fold', key, kind: run.kind, lines: run.lines, line: run.kind === 'same' ? run.lines.at(-1) : run.lines[0], open: isOpen })
      if (isOpen) run.lines.forEach(line => rows.push(lineRow(line, true)))
      continue
    }
    for (const line of run.lines) {
      if (isHit(line)) hits.push(line)
      addEvents(line.ms)
      add(line, lineRow(line, false))
    }
  }
  addEvents(Infinity)
  return { rows, hits, counts }
}

// The line that an address points at: the same time, else the first later one.
export function lineAt(lines, timestamp) {
  if (!timestamp) return null
  const exact = lines.find(l => l.timestamp === timestamp)
  if (exact) return exact
  const ms = Date.parse(timestamp)
  return Number.isNaN(ms) ? null : lines.find(l => l.ms >= ms) || null
}

// The text of Copy and Download. `nameOf` gives the worker of a line, or ''.
export const linesAsText = (lines, nameOf = () => '') => lines
  .map(l => [l.timestamp, nameOf(l), l.stream, l.text].filter(Boolean).join(' ')).join('\n')
