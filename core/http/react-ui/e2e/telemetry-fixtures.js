// Optional worker telemetry for the Workers specs and screenshots: tokens per
// second, GPU use, power, temperature, and the last-hour history. Plain data,
// no Playwright import. `kind` is 'full' (every worker that can reports
// everything), 'partial' (some workers report some values) or 'none'.

import { clusterNodes, clusterReplicas } from './swarm-fixtures.js'

const fresh = () => new Date(Date.now() - 4_000).toISOString()

// gpu-box-1 reports everything, edge-cpu reports a rate but no power or GPU,
// gpu-box-2 is down (so its numbers must not show), agent-host and gpu-box-3
// report nothing.
const FULL = {
  'n-gpu1': { tokens_per_second: 142.4, prompt_tokens_per_second: 1980, ttft_p50_ms: 310, ttft_p95_ms: 820, gpu_utilization_percent: 94, power_watts: 338, gpu_temperature_c: 71 },
  'n-edge': { tokens_per_second: 18.2 },
  'n-gpu2': { tokens_per_second: 80, power_watts: 200, gpu_utilization_percent: 50, gpu_temperature_c: 60 },
}
const PARTIAL = {
  'n-gpu1': { tokens_per_second: 96.5, gpu_utilization_percent: 58 },
  'n-edge': { power_watts: 41 },
}
const HOT = { 'n-gpu1': { ...FULL['n-gpu1'], gpu_temperature_c: 87 } }

export function telemetryNodes(kind = 'full') {
  const table = kind === 'full' ? FULL : kind === 'partial' ? PARTIAL : kind === 'hot' ? HOT : {}
  return clusterNodes().map(node => (table[node.id] ? { ...node, telemetry: { ...table[node.id], sampled_at: fresh() } } : node))
}

// A last-hour answer: one point every 30 s, a gentle wave around `base`. A
// `gaps` list of indexes leaves those points null.
export function historyAnswer(base, { count = 40, gaps = [], watts = true, gpu = true, end = Date.now() } = {}) {
  return {
    interval_seconds: 30,
    points: Array.from({ length: count }, (_, i) => {
      const gap = gaps.includes(i)
      return {
        ts: new Date(end - (count - 1 - i) * 30_000).toISOString(),
        tokens_per_second: gap ? null : Math.round((base + Math.sin(i / 3) * base * 0.2 + (i % 4)) * 10) / 10,
        power_watts: gap || !watts ? null : Math.round(base * 2.3 + 60 + Math.cos(i / 4) * 20),
        gpu_utilization_percent: gap || !gpu ? null : Math.min(99, Math.round(base * 0.6 + 10 + (i % 5))),
        vram_used_percent: gpu ? 60 + (i % 7) : null,
        ram_used_percent: 40 + (i % 3),
      }
    }),
  }
}

export function telemetryHistory(kind = 'full') {
  if (kind === 'none') return {}
  const out = { 'n-gpu1': historyAnswer(kind === 'full' ? 142 : 96, kind === 'partial' ? { gaps: [3, 4, 5], watts: false } : {}) }
  // edge-cpu has no GPU, so its history has a rate and memory alone.
  if (kind !== 'partial') out['n-edge'] = historyAnswer(18, { watts: false, gpu: false })
  return out
}

// Loaded replicas with a rate on the text model of the busy worker.
export function telemetryReplicas(kind = 'full') {
  return clusterReplicas().map(row => (kind !== 'none' && row.node_id === 'n-gpu1' && row.model_name === 'qwen3-8b-instruct' ? { ...row, tokens_per_second: 98.2 } : row))
}

// The optional telemetry of GET /api/resources on a single install.
export function localTelemetry(kind = 'full') {
  if (kind === 'none') return null
  const base = kind === 'full'
    ? { tokens_per_second: 64.3, prompt_tokens_per_second: 880, ttft_p50_ms: 240, gpu_utilization_percent: 71, power_watts: 182, gpu_temperature_c: 66 }
    : { tokens_per_second: 41, gpu_utilization_percent: 38 }
  return { ...base, sampled_at: fresh() }
}
