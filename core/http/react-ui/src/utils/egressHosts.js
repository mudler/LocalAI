// The "Always allowed hosts" list of Settings > Tools (chats_egress_allowed_hosts).
// The setting is a comma separated string of exact hosts, IP addresses (IPv6 in
// brackets when a port follows), address ranges (CIDR, such as 203.0.113.0/24)
// or whole-label patterns, each with an optional ":port". The server checks the same rules again and has the last
// word (core/config/chats_egress.go); the checks here only tell the person
// what is wrong before they apply.

export const MAX_ALLOWED_HOSTS = 64

const LABEL = /^[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?$/

// The entries of the setting value, in order, empty ones dropped.
export function hostEntries(value) {
  return String(value || '').split(',').map(s => s.trim()).filter(Boolean)
}

// The value of the setting for a list of entries.
export function hostsValue(entries) {
  return entries.join(', ')
}

function privateV4(parts) {
  const [a, b] = parts
  return a === 0 || a === 10 || a === 127 || (a === 100 && b >= 64 && b <= 127) ||
    (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || a >= 224
}

// The eight 16-bit groups of an IPv6 address, or null when it is not one. An
// embedded dotted quad ("::ffff:1.2.3.4") is read as its two groups.
function parseV6(text) {
  let t = text
  const tail = t.match(/(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/)
  if (tail) {
    const q = tail.slice(1).map(Number)
    if (q.some(n => n > 255)) return null
    t = t.slice(0, tail.index) + ((q[0] << 8) | q[1]).toString(16) + ':' + ((q[2] << 8) | q[3]).toString(16)
  }
  if (!/^[0-9a-f:]+$/.test(t) || t.includes(':::')) return null
  const halves = t.split('::')
  if (halves.length > 2) return null
  const side = (h) => (h === '' ? [] : h.split(':'))
  const head = side(halves[0])
  const rest = halves.length === 2 ? side(halves[1]) : []
  if ([...head, ...rest].some(g => g === '' || g.length > 4)) return null
  let groups
  if (halves.length === 2) {
    const fill = 8 - head.length - rest.length
    if (fill < 1) return null
    groups = [...head, ...Array(fill).fill('0'), ...rest]
  } else {
    groups = head
  }
  if (groups.length !== 8) return null
  return groups.map(g => parseInt(g, 16))
}

// Whether an IPv6 address (as eight groups) is outside the public internet:
// the same classes the server refuses without the private switch. The server
// has the last word; this only tells the person early.
function privateV6(g) {
  const v4 = (hi, lo) => [hi >> 8, hi & 255, lo >> 8, lo & 255]
  if (g.slice(0, 5).every(x => x === 0) && (g[5] === 0xffff || g[5] === 0)) return privateV4(v4(g[6], g[7]))
  if (g[0] === 0x64 && g[1] === 0xff9b && g.slice(2, 6).every(x => x === 0)) return privateV4(v4(g[6], g[7]))
  if (g[0] === 0x2002) return privateV4(v4(g[1], g[2]))
  return (g[0] & 0xfe00) === 0xfc00 || (g[0] & 0xffc0) === 0xfe80 || (g[0] & 0xff00) === 0xff00 ||
    (g[0] === 0x2001 && (g[1] === 0 || g[1] === 0xdb8))
}

// An IPv4 address as four numbers, or null.
function parseV4(text) {
  if (!/^[0-9.]+$/.test(text)) return null
  const parts = text.split('.')
  if (parts.length !== 4 || parts.some(p => p === '' || p.length > 3 || Number(p) > 255)) return null
  return parts.map(Number)
}

// Reads the range part of an entry: "203.0.113.0/24" or "2001:db8::/32".
// Returns { text } with the address cut to its prefix (IPv4 only; an IPv6
// range is kept as written), { private: bool } or { error }.
function checkRange(host) {
  const m = host.match(/^([0-9a-f.:]+)\/(\d{1,3})$/)
  if (!m) return { error: 'shape' }
  const bits = Number(m[2])
  if (m[1].includes(':')) {
    const g = parseV6(m[1])
    if (!g || bits < 1 || bits > 128) return { error: 'range' }
    return { text: host, private: privateV6(g), metadata: g[0] === 0xfd00 && g[1] === 0xec2 && g[7] === 0x254 && bits === 128 }
  }
  const q = parseV4(m[1])
  if (!q || bits < 1 || bits > 32) return { error: q ? 'range' : 'numeric' }
  const n = ((q[0] * 2 ** 24) + (q[1] << 16) + (q[2] << 8) + q[3]) >>> 0
  const mask = bits === 32 ? 0xffffffff : (0xffffffff << (32 - bits)) >>> 0
  const base = (n & mask) >>> 0
  const text = `${base >>> 24}.${(base >>> 16) & 255}.${(base >>> 8) & 255}.${base & 255}/${bits}`
  return { text, private: privateV4([base >>> 24, (base >>> 16) & 255]), metadata: bits === 32 && base === 0xa9fea9fe }
}

// Reads one typed entry. Returns { entry } with the canonical form (lower case,
// no trailing dot, punycode, ":port" only when given), or { error } with a key
// of settings.hosts.errors in the admin locale.
export function checkHost(raw, { existing = [], allowPrivate = false } = {}) {
  let text = String(raw || '').trim()
  if (!text) return { error: 'empty' }
  if (text.includes('://') || /[?#@\\\s]/.test(text)) return { error: 'shape' }
  let port = ''
  let host = text
  const colons = (text.match(/:/g) || []).length
  if (text.startsWith('[')) {
    const m = text.match(/^\[([^\]]+)\](?::(\d+))?$/)
    if (!m) return { error: 'shape' }
    host = m[1]
    port = m[2] || ''
  } else if (colons === 1) {
    ;[host, port] = text.split(':')
    if (!/^\d+$/.test(port)) return { error: 'port' }
  }
  if (port) {
    const n = Number(port)
    if (n < 1 || n > 65535 || n === 22 || n === 25) return { error: 'port' }
  }
  if (host.includes('/')) {
    // An address range: it matches only connections made to an IP address.
    const r = checkRange(host.toLowerCase())
    if (r.error) return { error: r.error }
    if (r.metadata) return { error: 'metadata' }
    if (r.private && !allowPrivate) return { error: 'private' }
    const entry = (r.text.includes(':') ? (port ? `[${r.text}]:${port}` : r.text) : (port ? `${r.text}:${port}` : r.text))
    if (existing.includes(entry)) return { error: 'duplicate', entry }
    if (existing.length >= MAX_ALLOWED_HOSTS) return { error: 'full' }
    return { entry }
  }
  let prefix = ''
  if (host.startsWith('*.')) { prefix = '*.'; host = host.slice(2) }
  if (host !== '*' && host.includes('*')) return { error: 'wildcard' }
  if (prefix && (!host || host === '*' || host.includes(':') || /^[0-9.]+$/.test(host))) return { error: 'wildcard' }
  host = host.toLowerCase().replace(/\.$/, '')
  if (host === '*' && !prefix) {
    // Public-address, ceiling and port enforcement belong to the owner.
  } else if (host.includes(':')) {
    // An IPv6 literal: public ones are fine, the private classes need the switch.
    const g = parseV6(host)
    if (!g) return { error: 'shape' }
    if (g.slice(0, 7).every(x => x === 0) && g[7] === 0) return { error: 'metadata' }
    if (g[0] === 0xfd00 && g[1] === 0x0ec2 && g[7] === 0x254) return { error: 'metadata' }
    if (!allowPrivate && privateV6(g)) return { error: 'private' }
  } else if (/^[0-9.]+$/.test(host)) {
    const q = parseV4(host)
    if (!q) return { error: 'numeric' }
    if (q[0] === 0 && q[1] === 0 && q[2] === 0 && q[3] === 0) return { error: 'metadata' }
    if (q[0] === 169 && q[1] === 254 && q[2] === 169 && q[3] === 254) return { error: 'metadata' }
    if (!allowPrivate && privateV4(q)) return { error: 'private' }
  } else {
    if (host === 'localhost' || host.endsWith('.localhost')) {
      if (!allowPrivate) return { error: 'private' }
    }
    let ascii = host
    try {
      ascii = new URL(`http://${host}`).hostname
    } catch {
      return { error: 'shape' }
    }
    if (!ascii || ascii.length > 253 || !ascii.split('.').every(l => l.length <= 63 && LABEL.test(l))) return { error: 'shape' }
    if (/^[0-9x.]+$/.test(ascii)) return { error: 'numeric' }
    host = ascii
    if (prefix && !host.split('.').every(l => /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(l))) return { error: 'wildcard' }
  }
  host = prefix + host
  const entry = port ? (host.includes(':') ? `[${host}]:${port}` : `${host}:${port}`) : (host.includes(':') ? `[${host}]` : host)
  if (existing.includes(entry)) return { error: 'duplicate', entry }
  if (existing.length >= MAX_ALLOWED_HOSTS) return { error: 'full' }
  return { entry }
}
