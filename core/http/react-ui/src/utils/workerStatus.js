import { isDown, nodeState } from './swarm.js'
import { LATE_MS } from './readings.js'
import { nodeConnections } from './workerRoster.js'
import { evictionOf } from '../components/nodes/nodeEviction.js'
import { formatBytes } from '../components/nodes/nodeStatus.js'

// What the list and the worker page say about a machine in a word or two.
// No React here, so the unit tests read it. `t` reads the swarm namespace and
// takes "cluster:" keys.

const TONES = { ok: 'ok', warn: 'warn', error: 'error', idle: 'idle' }

// The connections of a node that do not work now.
export function brokenConnections(node) {
  return nodeConnections(node).filter(connection => connection.state !== 'live')
}

// { tone, word, reason, title }: one word for the state, and a second line
// only when there is something to say. Healthy connections are not mentioned.
export function statusOf(node, reasons, t, { ageText, now = Date.now() } = {}) {
  const seenAt = node.last_heartbeat ? Date.parse(node.last_heartbeat) : NaN
  const late = Number.isFinite(seenAt) && now - seenAt > LATE_MS ? t('cluster:status.seen', { age: ageText(seenAt) }) : ''
  const state = nodeState(node)
  const base = { tone: TONES[state.level], word: t(`state.${state.key}`), reason: late, title: '' }
  if (isDown(node)) return { ...base, reason: late || t('row.noHeartbeat') }
  if (node.status === 'pending') return { ...base, word: t('cluster:status.pending'), reason: t('cluster:status.needsApproval') }
  if (node.status === 'draining') {
    return { ...base, reason: node.leaving_replicas > 0 ? t('cluster:status.replicasLeft', { count: node.leaving_replicas }) : late }
  }
  const broken = brokenConnections(node)[0]
  if (broken) {
    return {
      tone: 'warn',
      word: t('cluster:status.degraded'),
      reason: t(broken.state === 'reconnecting' ? 'cluster:status.retrying' : 'cluster:status.down', { connection: t(`cluster:conn.name.${broken.kind}`) }),
      title: broken.reason,
    }
  }
  const low = (reasons || []).find(reason => reason.startsWith('low'))
  return low ? { ...base, reason: t(`attention.${low}`) } : base
}

const VENDORS = { nvidia: 'NVIDIA', amd: 'AMD', intel: 'Intel', apple: 'Apple' }

// "NVIDIA · 48 GB VRAM", "Apple · 96 GB RAM", "CPU · 16 cores · 64 GB".
export function hardwareOf(node, t) {
  if (node.node_type === 'agent') return t('row.agent')
  const vendor = VENDORS[node.gpu_vendor]
  if (node.total_vram > 0) return t('cluster:hardware.vram', { vendor: vendor || 'GPU', size: formatBytes(node.total_vram) })
  const ram = node.total_ram > 0 ? formatBytes(node.total_ram) : null
  if (vendor) return ram ? t('cluster:hardware.ram', { vendor, size: ram }) : vendor
  return ['CPU', node.cpu_logical_cores > 0 ? t('cluster:hardware.cores', { count: node.cpu_logical_cores }) : null, ram].filter(Boolean).join(' · ')
}

// The tag of a worker whose unload choice differs from the cluster setting:
// 'keeps' (never unloads to make room), 'unloads', or null. With the setting
// unknown, a worker with a choice of its own is marked.
export function evictionException(node, cluster) {
  if (node.node_type === 'agent' || !node.distributed_memory_eviction) return null
  const { allowed, own } = evictionOf(node)
  if (!own || allowed === cluster) return null
  return allowed ? 'unloads' : 'keeps'
}
