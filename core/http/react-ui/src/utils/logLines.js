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
const LEVELS = { E: 'error', ERROR: 'error', CRITICAL: 'error', FATAL: 'error', W: 'warn', WARN: 'warn', WARNING: 'warn' }

// Only for a line that names no level. "0 errors" and "error = 0" are counts.
const ERROR_WORDS = /\berror(?!s?\s*(?:[=:]\s*)?(?:0\b|none\b|null\b))\b|\w(?:Error|Exception)\b|\bfailed\b|\bfailure\b|\bcannot\b|\bcould not\b|\bunable to\b|\bexception\b|^Traceback|\bout of memory\b|^panic:|\bfatal\b|segmentation fault|core dumped|terminate called|GGML_ASSERT/i
const WARN_WORDS = /\bwarn(?:ing)?\b|\w(?:Warning)\b|\bdeprecated\b|\bfalling back\b/i

export const stripAnsi = text => String(text ?? '').replace(ANSI, '')

export function levelOf(text) {
  if (text === HIDDEN_LINE) return 'hidden'
  const named = LLAMA.exec(text) || TAG.exec(text) || DATED.exec(text)
  if (named) return LEVELS[named[1]] || ''
  if (ERROR_WORDS.test(text) && !/\b0 errors?\b/i.test(text)) return 'error'
  return WARN_WORDS.test(text) ? 'warn' : ''
}

const body = text => text.replace(LLAMA, '')

// Lines with the same shape differ only in their numbers.
export function shapeOf(text) {
  const rest = body(text)
  if (/^llama_model_loader: - kv\b/.test(rest)) return 'kv'
  return rest.replace(/0x[0-9a-f]+/gi, '#').replace(/\d+(?:\.\d+)*/g, '#').replace(/\s+/g, ' ').trim()
}

// The part of the program that prints: "print_info", "slot print_timing".
export function sourceOf(text) {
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
// key of the worker (or of this server) that printed it.
export function prepareLine(line, seq, source) {
  const text = stripAnsi(line?.text)
  return { seq, source, timestamp: line?.timestamp || '', ms: Date.parse(line?.timestamp), stream: line?.stream === 'stderr' ? 'stderr' : 'stdout', text, level: levelOf(text) }
}

// The lines of several workers in one list. The sort is stable: the lines of
// one worker keep their order even when its clock stands still.
export function mergeLines(lists) {
  const some = lists.filter(l => l.length > 0)
  return some.length < 2 ? (some[0] || []) : some.flat().sort((a, b) => a.ms - b.ms)
}

const passes = (level, filter) => filter === 'all' || level === 'error' || (filter === 'problems' && level === 'warn')

export function filterLines(lines, { level = 'all', query = '', onlyMatches = false } = {}) {
  const q = query.trim().toLowerCase()
  return lines.filter(l => passes(l.level, level) && (!onlyMatches || !q || l.text.toLowerCase().includes(q)))
}

const SAME = 3 // lines of one shape that become one row
const BLOCK = 5 // lines of one source that become one row
const LOOK_AHEAD = 60 // lines of other workers between two lines of one run

// The end (exclusive) of the run that starts at `i`, and what it is.
function runAt(list, i) {
  const first = list[i]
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

// Workers print at the same time, so the lines of one run are not next to each
// other in the merged view. The runs are found for each worker, and each one is
// drawn at its first line. A run ends where the other workers printed a lot, so
// a fold never hides that much time.
function mergedRuns(lines) {
  const bySource = new Map()
  lines.forEach((line, i) => {
    if (!bySource.has(line.source)) bySource.set(line.source, [])
    bySource.get(line.source).push([line, i])
  })
  const out = []
  for (const entries of bySource.values()) {
    for (let from = 0; from < entries.length;) {
      let to = from + 1
      while (to < entries.length && entries[to][1] - entries[to - 1][1] <= LOOK_AHEAD) to++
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

// The rows to draw:
//   { type: 'day', key, day }                      the date changes here
//   { type: 'line', key, line, inFold }
//   { type: 'fold', key, kind, lines, line, open } a run of similar lines; `line` is the one to show
// and `hits` (the lines with the searched text) and `counts`.
//
//   open   Set of the fold keys that are open
//   mark   seq of the linked line, never hidden in a fold
export function buildRows(lines, { level = 'all', query = '', onlyMatches = false, fold = true, merged = false, open = new Set(), mark = null, today = clockOf(Date.now()).day } = {}) {
  const q = query.trim().toLowerCase()
  const counts = { all: lines.length, problems: 0, errors: 0 }
  for (const l of lines) {
    if (l.level === 'error') { counts.errors++; counts.problems++ } else if (l.level === 'warn') counts.problems++
  }
  const list = filterLines(lines, { level, query, onlyMatches })
  const isHit = l => q !== '' && l.text.toLowerCase().includes(q)
  // A narrowed list shows each line that was asked for.
  const folding = fold && level === 'all' && !(onlyMatches && q)
  const runs = !folding ? list.map(l => ({ kind: '', lines: [l] })) : merged ? mergedRuns(list) : plainRuns(list)

  const rows = []
  const hits = []
  let day = today
  const add = (line, row) => {
    const next = Number.isNaN(line.ms) ? day : clockOf(line.ms).day
    // The first day is named only when it is not today.
    if (next !== day) { rows.push({ type: 'day', key: `d${line.seq}`, day: next }); day = next }
    rows.push(row)
  }
  for (const run of runs) {
    if (run.kind && !run.lines.some(l => isHit(l) || l.seq === mark)) {
      const key = `f${run.lines[0].seq}`
      const isOpen = run.kind !== 'hidden' && open.has(key)
      add(run.lines[0], { type: 'fold', key, kind: run.kind, lines: run.lines, line: run.kind === 'same' ? run.lines.at(-1) : run.lines[0], open: isOpen })
      if (isOpen) run.lines.forEach(line => rows.push({ type: 'line', key: `l${line.seq}`, line, inFold: true }))
      continue
    }
    for (const line of run.lines) {
      if (isHit(line)) hits.push(line)
      add(line, { type: 'line', key: `l${line.seq}`, line })
    }
  }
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
