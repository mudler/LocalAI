// What changed on this server, as pure functions so the unit tests drive them
// without a browser. Two sources become one list: the update runs the server
// keeps (GET /api/updates/runs) and the record of single operations (GET
// /api/operations/history). An entry is
//
//   { id, type: 'run'|'single', at, seconds, who, runId?, items: [item] }
//
//   at        when it ended, ISO
//   seconds   how long it took; null when the server does not know
//   who       { kind, name }: who asked, null when the server does not know.
//             kind is person, assistant, api_key, auto or addon; name is the
//             account (for an add-on its id) and '' when it is not known
//   item      { key, kind: 'backend'|'model'|'addon', action, name, from, to,
//               outcome, retryable, resolved, nodes, source }
//             from and to are '' when the server does not record them;
//             source is the run item or the record it was read from
//
// The user and the versions are optional everywhere: a page leaves out what is
// not known and never fills it in.
import { countsAsAttention } from './upgradeRun.js'

export const HISTORY_KINDS = ['all', 'backend', 'model', 'addon']
export const HISTORY_WHO = ['anyone', 'person', 'assistant', 'api_key', 'auto', 'addon']
export const OUTCOMES = ['done', 'rolled_back', 'failed', 'unconfirmed', 'skipped', 'cancelled']
export const SUMMARY_DAYS = 7

const DAY_MS = 24 * 60 * 60 * 1000
// A longer time than this is not a duration but a wrong start time: a record
// without one starts at the zero time of the server.
const MAX_SECONDS = 24 * 60 * 60

const ITEM_OUTCOME = {
  updated: 'done', failed: 'failed', rolled_back: 'rolled_back', cancelled: 'cancelled', skipped: 'skipped', unconfirmed: 'unconfirmed',
}
const RUN_KIND = { gallery: 'backend', library: 'backend', addon: 'addon', model: 'model' }

export function secondsBetween(start, end) {
  const a = Date.parse(start || '')
  const b = Date.parse(end || '')
  if (Number.isNaN(a) || Number.isNaN(b) || b < a) return null
  const seconds = Math.round((b - a) / 1000)
  return seconds > MAX_SECONDS ? null : seconds
}

export function opKind(op) {
  if (op.isAddon || op.isPlugin) return 'addon'
  return op.isBackend ? 'backend' : 'model'
}

function actionOf(op) {
  if (op.isDeletion || op.taskType === 'deletion') return 'remove'
  if (op.taskType === 'staging') return 'stage'
  if (op.taskType === 'rollback') return 'rollback'
  return op.taskType === 'upgrade' ? 'update' : 'install'
}

// Who asked for a change, from the source and the account the server recorded.
export function whoOf(source, userID, userNames) {
  if (!HISTORY_WHO.slice(1).includes(source)) return null
  if (source === 'auto') return { kind: 'auto', name: '' }
  return { kind: source, name: source === 'addon' ? (userID || '') : (userNames.get(userID) || '') }
}

// Who started an update run. An add-on starts one under its own name.
export function whoOfRun(run, userNames) {
  const addon = /^addon:(.+)$/.exec(run.actor || '')
  if (addon) return whoOf('addon', addon[1], userNames)
  return whoOf(['auto', 'assistant'].includes(run.source) ? run.source : 'person', run.actor, userNames)
}

// A build without a version is known by its digest: its first characters tell
// it from another one.
export function shortVersion(version) {
  const digest = /^(?:sha256:)?([0-9a-f]{40,})$/i.exec(version || '')
  return digest ? digest[1].slice(0, 12) : (version || '')
}

function runEntry(run, userNames) {
  return {
    id: `run:${run.id}`,
    type: 'run',
    runId: run.id,
    at: run.finished_at || run.created_at,
    seconds: run.finished_at ? secondsBetween(run.created_at, run.finished_at) : null,
    who: whoOfRun(run, userNames),
    items: (run.items || []).map(item => ({
      key: item.key,
      kind: RUN_KIND[item.kind] || 'backend',
      action: 'update',
      name: item.title || item.name,
      from: shortVersion(item.from),
      to: shortVersion(item.to),
      outcome: ITEM_OUTCOME[item.phase] || 'unconfirmed',
      problem: countsAsAttention(item),
      retryable: Boolean(item.retryable) && !item.resolved,
      resolved: Boolean(item.resolved),
      nodes: Array.isArray(item.nodes) ? item.nodes.length : 0,
      source: item,
    })),
  }
}

function recordOutcome(rec) {
  if (rec.outcome === 'cancelled') return 'cancelled'
  if (rec.unconfirmed) return 'unconfirmed'
  if (rec.outcome !== 'failed') return 'done'
  return rec.rolledBack ? 'rolled_back' : 'failed'
}

// Whether the same work can be asked for again from its record. A removal is
// not repeated by an install, the router starts a staging job, an add-on is
// reviewed on its own page, an import is in no gallery to install it from, and a
// roll back is offered where the server says it still can.
function recordRetryable(rec) {
  return ['failed', 'cancelled'].includes(rec.outcome) && !rec.imported && opKind(rec) !== 'addon' && !['remove', 'stage', 'rollback'].includes(actionOf(rec))
}

function recordEntry(rec, userNames) {
  const outcome = recordOutcome(rec)
  return {
    id: `job:${rec.jobID}`,
    type: 'single',
    at: rec.finishedAt,
    // The time of an install that was paused is not how long it took.
    seconds: rec.wasPaused ? null : secondsBetween(rec.startedAt, rec.finishedAt),
    who: whoOf(rec.source, rec.userID, userNames),
    items: [{
      key: rec.jobID,
      kind: opKind(rec),
      action: actionOf(rec),
      name: rec.name || rec.id,
      from: shortVersion(rec.fromVersion),
      to: shortVersion(rec.toVersion),
      outcome,
      problem: ['failed', 'rolled_back', 'unconfirmed'].includes(outcome),
      retryable: recordRetryable(rec),
      resolved: false,
      nodes: 0,
      source: rec,
    }],
  }
}

// The jobs that belong to an item of a run: they are listed with the run.
export function runJobs(runs) {
  return new Set((runs || []).flatMap(run => (run.items || []).map(item => item.job_id)).filter(Boolean))
}

// Whether an operation is the work of an item of one of these runs. An add-on
// upgrade this browser follows names the server's job beside its own id.
export function inRun(op, jobs) {
  return jobs.has(op.jobID) || Boolean(op.galleryJobId && jobs.has(op.galleryJobId))
}

// The operations that no item of the run does. An item that starts has no job id
// yet while its operation is already listed: it is known by its name.
export function outsideRun(operations, run) {
  if (!run) return operations
  const jobs = runJobs([run])
  const starting = new Set((run.items || []).filter(i => !i.job_id).map(i => `${RUN_KIND[i.kind] || 'backend'}:${i.name}`))
  return operations.filter(op => !inRun(op, jobs) && !starting.has(`${opKind(op)}:${op.name}`))
}

// Every finished change, newest first. `userNames` maps a user id to a name.
// `operations` are the live ones: a failure that still waits for a person is
// shown with its actions, not here once more. The records of an update run are
// told by the run, or by nothing once the run was dropped.
export function historyEntries({ runs = [], records = [], operations = [], userNames = new Map() } = {}) {
  const jobs = runJobs(runs)
  const seen = new Set(operations.map(op => op.jobID))
  const single = records.filter((rec) => {
    if (rec.inRun || inRun(rec, jobs) || seen.has(rec.jobID)) return false
    seen.add(rec.jobID)
    return true
  })
  const entries = [
    ...runs.filter(run => run.state !== 'running' && (run.items || []).length > 0).map(run => runEntry(run, userNames)),
    ...single.map(rec => recordEntry(rec, userNames)),
  ].sort((a, b) => (Date.parse(b.at) || 0) - (Date.parse(a.at) || 0))
  return withoutOldRetries(entries)
}

// A single change that a newer one of the same thing followed is not offered
// again: the newer one is the state of today. A run says so itself (resolved).
function withoutOldRetries(entries) {
  const later = new Set()
  return entries.map((entry) => {
    const ids = entry.items.map(i => `${i.kind}:${i.source.nodeID || ''}:${i.name}`)
    const out = entry.type === 'single' && later.has(ids[0])
      ? { ...entry, items: entry.items.map(i => ({ ...i, retryable: false })) }
      : entry
    for (const id of ids) later.add(id)
    return out
  })
}

// The entries a filter leaves. A run keeps only its items that match, so a
// backend filter does not show the models of a mixed run.
export function filterEntries(entries, { kind = 'all', who = 'anyone', problems = false } = {}) {
  return entries
    .filter(e => who === 'anyone' || e.who?.kind === who)
    .map(e => ({ ...e, items: e.items.filter(i => (kind === 'all' || i.kind === kind) && (!problems || i.problem)) }))
    .filter(e => e.items.length > 0)
}

const startOfDay = (ms) => { const d = new Date(ms); return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime() }

// The entries by local day: [{ day, ago, entries }], ago 0 for today. Entries
// arrive newest first and stay so.
export function groupByDay(entries, now = Date.now()) {
  const today = startOfDay(now)
  const out = []
  for (const entry of entries) {
    const at = Date.parse(entry.at)
    if (Number.isNaN(at)) continue
    const day = startOfDay(at)
    let group = out[out.length - 1]
    if (!group || group.day !== day) {
      // A day is 23 or 25 hours long when the clock changes.
      group = { day, ago: Math.round((today - day) / DAY_MS), entries: [] }
      out.push(group)
    }
    group.entries.push(entry)
  }
  return out
}

export function countOutcomes(items) {
  const out = { total: items.length }
  for (const outcome of OUTCOMES) out[outcome] = items.filter(i => i.outcome === outcome).length
  return out
}

// The changes of the last seven days, counted by item: a run of three updates
// is three changes.
export function summaryOf(entries, now = Date.now()) {
  return countOutcomes(entries.filter(e => now - Date.parse(e.at) < SUMMARY_DAYS * DAY_MS).flatMap(e => e.items))
}

// The one outcome a run shows: the most serious one of its items.
export function worstOutcome(items) {
  for (const outcome of ['failed', 'rolled_back', 'unconfirmed']) if (items.some(i => i.outcome === outcome)) return outcome
  if (items.some(i => i.outcome === 'skipped' && i.problem)) return 'skipped'
  if (items.some(i => i.outcome === 'done')) return 'done'
  return items.some(i => i.outcome === 'cancelled') ? 'cancelled' : 'skipped'
}

// The runs that wait for a person: the end was not dismissed and an item did
// not reach its version, which nothing has replaced since.
export function runsNeedingYou(runs) {
  return (runs || [])
    .filter(run => run.state !== 'running' && !run.dismissed)
    .map(run => ({ run, items: (run.items || []).filter(i => !i.resolved && countsAsAttention(i)) }))
    .filter(entry => entry.items.length > 0)
}

// ---- The address of the page -------------------------------------------------

export const TABS = ['available', 'running', 'history']

// The tab an address asks for. Without a tab, a run opens where it is: `run`
// is the run the address names once it was read (null when the server does not
// have it any more). The filter of the old Updates page opens the list it
// filtered.
export function tabOf(params, run = null) {
  const tab = params.get('tab')
  if (TABS.includes(tab)) return tab
  if (params.get('run')) return run && run.state === 'running' ? 'running' : 'history'
  return params.get('filter') === 'updating' ? 'running' : 'available'
}
