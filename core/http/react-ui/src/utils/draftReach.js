// What GET /api/chats/draft/reach does not take into account, added by the
// page so that a new chat is never shown as safer than it will be: the network
// picked for the chat's commands, and the tools its project attaches. Pure, so
// a node test drives them.

const RANK = { local: 0, tools: 1, remote: 2 }

// The switches to ask about: a tool the project attaches runs although the
// draft switched it off, so it is not named as off.
export function reachSwitches(switches, attached) {
  if (!switches || !attached) return switches
  const addons = new Set(attached.addons || [])
  const mcp = new Set([
    ...(attached.mcp_servers || []),
    ...(attached.connectors || []).map((c) => `connector:${String(c).replace(/^connector:/, '')}`),
  ])
  return {
    ...switches,
    addons_off: (switches.addons_off || []).filter((id) => !addons.has(id)),
    mcp_off: (switches.mcp_off || []).filter((key) => !mcp.has(key)),
  }
}

// The server rates the network a new chat starts with, not the one picked on
// the page, which is saved with the chat when it is created. A picked network
// that reaches outside replaces an answer that says it is off. A picked
// network that is more closed than the default is left as the server said.
export function withDraftNetwork(reach, network) {
  const preset = network?.effective
  if (!reach || !preset || preset === 'off') return reach
  let changed = false
  const reasons = (reach.reasons || []).map((r) => {
    if (r.code !== 'shell_offline' && r.code !== 'shell_rules') return r
    changed = true
    return { ...r, code: 'shell_network', level: 'tools', detail: preset }
  })
  if (!changed) return reach
  const level = RANK[reach.level] === 0 ? 'tools' : reach.level
  return { ...reach, level, reasons: reasons.sort((a, b) => (RANK[b.level] ?? 2) - (RANK[a.level] ?? 2)) }
}

// Marks the reasons whose switch is locked, so the panel offers no action
// that would do nothing.
export function withLocked(reach, { builtins = [], servers = [], connectors = [] } = {}) {
  if (!reach) return reach
  const locked = (row) => Boolean(row?.readOnly || row?.fromProject)
  const isLocked = (r) => {
    if (r.code === 'mcp_server') return locked(servers.find((s) => s.name === r.subject))
    if (r.code === 'mcp_connector') return locked(connectors.find((c) => c.id === r.subject))
    // The other reasons of a built-in group have the group's own id as code.
    const group = { client_tools: 'localai_client', admin_tools: 'localai_admin' }[r.code] || r.code
    return locked(builtins.find((b) => b.group === group))
  }
  return { ...reach, reasons: (reach.reasons || []).map((r) => (isLocked(r) ? { ...r, locked: true } : r)) }
}
