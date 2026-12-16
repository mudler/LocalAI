// The per-node choice "unload idle models to make room" (the API's
// distributed_memory_eviction): what the node list shows, what the panel
// offers, and the words that explain it. The list API gives one value per
// node, { allowed, source }, with source override (an admin chose it for the
// node), worker (the node reports its own), cluster (the Settings switch) or
// default. Only an admin value can be changed from here.

export const EVICTION_MODES = ['inherit', 'allow', 'never']

// evictionOf reads the effective value of a node. `mode` is the admin's choice:
// a worker's own value is not one, so the control reads Inherit there while the
// tag says the node sets it itself.
export function evictionOf(node) {
  const raw = node?.distributed_memory_eviction
  const allowed = Boolean(raw?.allowed)
  const source = raw?.source === 'override' || raw?.source === 'worker' ? raw.source : 'cluster'
  const own = source !== 'cluster'
  return {
    allowed,
    source,
    own,
    mode: source === 'override' ? (allowed ? 'allow' : 'never') : 'inherit',
    // The words of the tag, the accent when the node overrides the cluster, and
    // the icon (the words carry the meaning, not the colour).
    labelKey: `eviction.value.${allowed ? 'allowed' : 'never'}${own ? 'Node' : 'Cluster'}`,
    tone: own ? 'accent' : 'neutral',
    icon: allowed ? 'swap' : 'lock',
  }
}

// The state of the cluster switch, from the settings when they are known, else
// from a node that follows it (such a node shows the switch's value). null when
// neither says.
export function clusterEviction(settings, nodes) {
  if (typeof settings?.distributed_memory_eviction === 'boolean') return settings.distributed_memory_eviction
  const follower = (nodes || []).find(node => node?.distributed_memory_eviction && evictionOf(node).source === 'cluster')
  return follower ? evictionOf(follower).allowed : null
}

// How many nodes follow the cluster, always allow it and never do it.
export function evictionCounts(nodes) {
  const counts = { follow: 0, allow: 0, never: 0 }
  for (const node of nodes || []) {
    const { allowed, own } = evictionOf(node)
    if (!own) counts.follow += 1
    else if (allowed) counts.allow += 1
    else counts.never += 1
  }
  return { ...counts, override: counts.allow + counts.never }
}

// The key of the sentence that says why the node has its value. `cluster` is
// the state of the switch (true, false or null when unknown).
export function reasonKey(node, cluster) {
  const { source, allowed } = evictionOf(node)
  if (source === 'worker') return allowed ? 'eviction.why.workerAllow' : 'eviction.why.workerNever'
  const state = cluster === true ? 'On' : cluster === false ? 'Off' : 'Unknown'
  if (source === 'cluster') return `eviction.why.inherit${state}`
  return `eviction.why.${allowed ? 'allow' : 'never'}${state}`
}

// What the node does when it is full, in one sentence.
export const effectKey = node => (evictionOf(node).allowed ? 'eviction.what.allowed' : 'eviction.what.never')

// The body PUT /api/nodes/:id/limits takes: Inherit clears the admin value.
export const evictionBody = mode => ({ distributed_memory_eviction: mode })

// Only an administrator changes it. Without sign-in every visitor is one.
export const canEditEviction = isAdmin => Boolean(isAdmin)
