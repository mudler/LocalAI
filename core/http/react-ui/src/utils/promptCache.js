import { formatBytes } from './format.js'

// The states the prompt cache janitor reports (pkg/promptcache, State), with
// the tone and the words of the Settings page.
export const PROMPT_CACHE_STATES = {
  on: { tone: 'ok', label: 'On' },
  paused_low_disk: { tone: 'warn', label: 'Paused: low disk' },
  disabled_disk_full: { tone: 'error', label: 'Off: disk almost full' },
  unknown: { tone: 'idle', label: 'Disk not read yet' },
}

export function promptCacheState(st) {
  return PROMPT_CACHE_STATES[st?.state] || PROMPT_CACHE_STATES.unknown
}

// Why the tier is off on one node (promptcachesvc, the Off constants), in the
// words of the Settings page.
export const PROMPT_CACHE_OFF_REASONS = {
  no_path: 'Off: no cache directory',
  switched_off: 'Off',
  network_disk: 'Off: network disk',
  not_writable: 'Off: not writable',
}

// The chip label of a node with the tier off.
export function promptCacheOffLabel(reason) {
  return PROMPT_CACHE_OFF_REASONS[reason] || 'Off'
}

// The one-line message of a node with the tier off for a reason the operator
// can fix, else null.
export function promptCacheOffMessage(reason) {
  if (reason === 'network_disk') {
    return 'Off: the cache directory is on a network disk. Set a directory on a local disk with --prompt-cache-path or LOCALAI_PROMPT_CACHE_PATH on this node.'
  }
  if (reason === 'not_writable') {
    return 'Off: the cache directory is not writable. Set a writable directory on a local disk with --prompt-cache-path or LOCALAI_PROMPT_CACHE_PATH on this node.'
  }
  if (reason === 'no_path') {
    return 'Off: this node has no cache directory. Set --data-path or --prompt-cache-path on it.'
  }
  return null
}

// The one-line message of a state that needs attention, else null.
export function promptCacheMessage(st) {
  if (!st) return null
  if (st.state === 'paused_low_disk') {
    return `The disk has ${formatBytes(st.free_bytes)} free, under the low mark of ${formatBytes(st.low_watermark_bytes)}. The cache writes nothing new and deletes its oldest entries until the disk has that much free again.`
  }
  if (st.state === 'disabled_disk_full') {
    return `The disk has ${formatBytes(st.free_bytes)} free, under the critical mark of ${formatBytes(st.critical_watermark_bytes)}. The cache is off until the free space is above ${formatBytes(st.low_watermark_bytes)} again.`
  }
  return null
}

// The one-line total of a report with several nodes (distributed mode), else
// null. It counts the nodes that answered and says how many did not.
export function promptCacheTotal(data) {
  const nodes = data?.nodes || []
  const t = data?.total
  if (nodes.length < 2 || !t) return null
  let line = `${formatBytes(t.bytes || 0)} in ${t.files || 0} ${t.files === 1 ? 'entry' : 'entries'} on ${t.nodes || 0} ${t.nodes === 1 ? 'node' : 'nodes'}`
  if (t.cap_bytes > 0) line += `, of at most ${formatBytes(t.cap_bytes)}`
  line += '.'
  if (t.unreachable > 0) line += ` ${t.unreachable} ${t.unreachable === 1 ? 'node did' : 'nodes did'} not answer.`
  return line
}

// Why the server refuses, or turned off, the cluster copy.
export const CLUSTER_COPY_OFF_REASONS = ['disk_cache_off', 'no_common_store']

// Why there is no cluster copy, for the whole report (GET /api/prompt-cache)
// or for one of its nodes: a tone and a key under admin:promptCacheCluster.
// Null when nothing stands in the way.
export function clusterCopyState(status) {
  const cluster = status?.cluster
  if (!cluster) return null
  const say = (tone, reason) => ({ tone, key: `promptCacheCluster.reason.${reason}` })
  if (CLUSTER_COPY_OFF_REASONS.includes(cluster.off_reason)) return say('warn', cluster.off_reason)
  if (cluster.supported === false) return say('warn', 'unsupported')
  const state = status.status?.state
  if (state === 'paused_low_disk') return say('warn', state)
  if (state === 'disabled_disk_full') return say('error', state)
  return null
}

// The reason code of a refused save of the switch, else null.
export function clusterCopyRefusal(err) {
  if (err?.status !== 409) return null
  const text = [err.message, err.body?.error, err.body?.error?.message].filter(s => typeof s === 'string').join(' ')
  return CLUSTER_COPY_OFF_REASONS.find(code => text.includes(code)) || null
}

// The counts of entries a node did not upload, as [reason, count] pairs.
export function clusterSkips(cluster) {
  return ['too_large', 'superseded', 'opt_out', 'purged']
    .map(reason => [reason, cluster?.skipped?.[reason] || 0])
    .filter(([, n]) => n > 0)
}

// True when the cache of a node is paused or off because of the disk.
export function promptCacheNeedsSpace(st) {
  return st?.state === 'paused_low_disk' || st?.state === 'disabled_disk_full'
}

// The numbers of a banner: free space, the marks, and how much is missing to
// reach the low mark.
export function promptCacheNumbers(st) {
  const free = st?.free_bytes || 0
  const low = st?.low_watermark_bytes || 0
  return {
    free,
    total: st?.total_bytes || 0,
    low,
    critical: st?.critical_watermark_bytes || 0,
    short: Math.max(low - free, 0),
  }
}

// formatBytes rounded up to the digit it shows, so that freeing the stated
// amount is always enough.
export function formatBytesUp(n) {
  if (!(n > 0)) return '0 B'
  const unit = 1024 ** Math.floor(Math.log(n) / Math.log(1024))
  return formatBytes((Math.ceil((n / unit) * 10) / 10) * unit)
}

// The title of the banner of a node that needs space: the action and the
// number first. node is the name of a worker, empty for this server.
export function promptCacheBannerTitle(st, node) {
  const state = st?.state === 'disabled_disk_full' ? 'off' : 'paused'
  const { short } = promptCacheNumbers(st)
  // Nothing to ask for: the space is there, or the node gave no numbers.
  if (!short) return state === 'off' ? 'The disk prompt cache is off: the disk is almost full' : 'The disk prompt cache is paused: low disk space'
  return `Free ${formatBytesUp(short)} on ${node || 'this server'}: disk prompt cache ${state}`
}

// Why LocalAI did not free the space itself, as a code: off, dry_run,
// no_report, failed, nothing or not_enough. The server words the same causes
// in the inbox (core/services/diskalert).
export function reclaimCause(st, reclaim) {
  const r = st?.reclaimed
  if (reclaim && !reclaim.on) return 'off'
  if (reclaim?.dry_run || r?.dry_run) return 'dry_run'
  if (!r) return 'no_report'
  if (r.failed > 0) return 'failed'
  return r.files ? 'not_enough' : 'nothing'
}

// The sentence of each cause, for the Settings page.
export function reclaimCauseLine(st, reclaim) {
  switch (reclaimCause(st, reclaim)) {
    case 'off': return 'LocalAI did not free it: automatic reclaim is off.'
    case 'dry_run': return 'LocalAI did not free it: automatic reclaim only logs (dry run).'
    case 'no_report': return 'No reclaim run is reported yet.'
    case 'failed': return 'LocalAI could not delete some of its own files. The log of the node says why.'
    case 'nothing': return 'LocalAI could not free it: it found nothing of its own that it may delete.'
    default: return `LocalAI freed ${formatBytes(st.reclaimed.bytes || 0)} of its own files, which was not enough.`
  }
}

// The name of each tier of the reclaimer, in the order it runs them.
export const RECLAIM_TIERS = [
  { id: 'staging', label: 'Download leftovers' },
  { id: 'prompt_cache', label: 'Cached prompts' },
  { id: 'backends', label: 'Previous backend builds' },
  { id: 'staged_models', label: 'Staged copies of models' },
]

// The lines of a dry-run report for the confirm dialog: one per tier that has
// something to delete, with its size and its count.
export function reclaimPlanLines(report) {
  const items = report?.items || []
  return RECLAIM_TIERS
    .map(t => {
      const own = items.filter(i => i.tier === t.id)
      return { id: t.id, label: t.label, files: own.length, bytes: own.reduce((n, i) => n + (i.size || 0), 0), names: own.slice(0, 3).map(i => i.id) }
    })
    .filter(l => l.files > 0)
}

// One sentence that says whether a plan reaches the target.
export function reclaimPlanOutcome(report) {
  if (!report) return null
  const freed = formatBytes(report.freed || 0)
  if (report.met) return `This frees ${freed} and brings the disk above the low mark.`
  return `This frees ${freed}, which is not enough to reach the low mark of ${formatBytes(report.low || 0)}.`
}

// The message of a failed reclaim call, in the words of the page.
export function reclaimErrorMessage(err) {
  const m = String(err?.message || '')
  if (/switched off/i.test(m)) return 'The reclaimer is switched off. Turn on "Free space before pausing" in the settings below.'
  if (/already going on/i.test(m)) return 'A reclaim run is already going on. Try again in a minute.'
  return m || 'Could not free space.'
}

// The settings section that holds the low free space mark and the reclaim
// switches. The banner, the inbox items and the server write the same link.
export const RECLAIM_SETTINGS_LINK = '/app/settings?group=memory#settings-field-prompt_cache_disk_reclaim'

// The one setting an inbox action may save: the switch of the automatic
// reclaim.
export const RECLAIM_SETTING_KEY = 'prompt_cache_disk_reclaim'

// What the reclaim switches are now.
export function reclaimSwitchesLine(reclaim) {
  if (!reclaim) return ''
  if (!reclaim.on) return 'Automatic reclaim is off.'
  if (reclaim.dry_run) return 'Automatic reclaim only logs (dry run).'
  return 'Automatic reclaim is on.'
}

// The actions of an inbox item about the disk prompt cache, as the server
// wrote them in the params. Only the three kinds below run, and only for the
// codes of this feature: a link must stay inside the app, and a setting
// action may only turn the automatic reclaim on. Anything else is dropped.
export function diskActionsOf(n) {
  if (typeof n?.code !== 'string' || !n.code.startsWith('promptCache.disk.')) return []
  const list = Array.isArray(n.params?.actions) ? n.params.actions : []
  const out = []
  for (const a of list) {
    if (!a || typeof a.id !== 'string' || typeof a.label !== 'string' || !a.label) continue
    if (a.kind === 'reclaim') out.push({ id: a.id, kind: 'reclaim', label: a.label })
    else if (a.kind === 'link' && typeof a.to === 'string' && a.to.startsWith('/app/') && !a.to.startsWith('//')) out.push({ id: a.id, kind: 'link', label: a.label, to: a.to })
    else if (a.kind === 'setting' && a.key === RECLAIM_SETTING_KEY && a.value === true) out.push({ id: a.id, kind: 'setting', label: a.label, key: a.key, value: true })
  }
  return out
}
