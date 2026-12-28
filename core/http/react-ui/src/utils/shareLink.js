// The share link of a join token, apart from drawing it. No React here, so the
// unit tests read it.
//
// A link looks like localai://join?v=1&u=<address>&t=<token>&e=<expiry>&i=<id>&n=<name>.
// The address (`u`) is the one the other instance connects to. The page lets the
// person change it, because the address the server guessed may not be one the
// other machine can reach. Every other parameter stays as it is.

const PREFIX = 'localai://join?'

function paramsOf(link) {
  const text = String(link || '')
  if (!text.startsWith(PREFIX)) return null
  return new URLSearchParams(text.slice(PREFIX.length))
}

// The address of a share link (its `u` parameter), or '' when the link has none
// or is not a share link.
export function shareLinkAddress(link) {
  return paramsOf(link)?.get('u') || ''
}

// An address as the other instance connects to it: a bare host or host:port
// gets http://, an address with http:// or https:// stays as typed.
export function withScheme(address) {
  const text = String(address || '').trim()
  if (!text) return ''
  return /^https?:\/\//i.test(text) ? text : `http://${text}`
}

// The link with its `u` parameter replaced by `address`. The other parameters
// keep their order and their value. A link that is not a share link, or an
// address that is empty, leaves the link as it was.
export function withShareLinkAddress(link, address) {
  const params = paramsOf(link)
  const next = withScheme(address)
  if (!params || !next) return String(link || '')
  params.set('u', next)
  return PREFIX + params.toString()
}

// Whether an address names this machine only: localhost, 127.x.x.x or ::1. An
// address may be a URL or a bare host with an optional port.
export function isLoopbackAddress(address) {
  const text = String(address || '').trim()
  if (!text) return false
  let host = ''
  try {
    host = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `http://${text}`).hostname
  } catch {
    return false
  }
  host = host.replace(/^\[|\]$/g, '').toLowerCase()
  return host === 'localhost' || host === '::1' || /^127(\.\d{1,3}){3}$/.test(host)
}
