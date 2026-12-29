// Helpers of the Paperless page. No React, so a node test drives them.
//
// The address rules follow ParseServer of addons/paperless/internal/plapi, so
// the page refuses what the add-on would refuse at the first call instead of
// saving a connection that cannot work.

// The longest entry the host keeps on the list of a connection, in characters
// (MaxResourceKeyRunes of core/services/studio/connectors).
export const MAX_SERVER = 200

// A Paperless API token is a header value: the page refuses what cannot go in
// "Authorization: Token <token>". The add-on refuses the same characters.
export function tokenProblem(form) {
  const token = (form.token || '').trim()
  if (!token) return ''
  if (/[\s"\\]/.test(token) || /[\u0000-\u001f\u007f]/.test(token)) return 'tokenSpace'
  return ''
}

// The secret the field makes: the token, or '' when not typed or not right.
export function paperlessSecret(form) {
  return tokenProblem(form) ? '' : (form.token || '').trim()
}

// The path of an address as written, before the URL parser of the browser
// folds "..", "//" and percent escapes away: everything after the host.
function rawPath(address) {
  const m = /^[a-z][a-z0-9+.-]*:\/\/[^/?#]*(.*)$/i.exec(address)
  return m ? m[1] : ''
}

// What is wrong with the server address, as a key of the page's words, or ''.
// An empty address is no problem on an untouched form: extraValid asks for one.
export function serverIssue(address) {
  const a = String(address || '').trim()
  if (a === '') return ''
  if (/[\s\\]/.test(a) || /[\u0000-\u001f\u007f]/.test(a)) return 'serverShape'
  let u
  try { u = new URL(a) } catch (_e) { return 'serverShape' }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return 'serverScheme'
  if (!u.hostname) return 'serverShape'
  if (u.username || u.password || /^[a-z]+:\/\/[^/?#]*@/i.test(a)) return 'serverUser'
  if (u.search || u.hash || a.includes('?') || a.includes('#')) return 'serverQuery'
  const path = rawPath(a)
  if (path.includes('..') || path.includes('//') || path.includes('%') || u.pathname.includes('%')) return 'serverPath'
  if (composeServerKey(a).length > MAX_SERVER) return 'serverLong'
  return ''
}

// The entry the binding lists: the address with no trailing slash. It is what
// the model passes as `server`, and the host compares it with this list.
export function composeServerKey(address) {
  return String(address || '').trim().replace(/\/+$/, '')
}

// The name a new connection gets from its address.
export function defaultName(address) {
  try { return `Paperless: ${new URL(String(address).trim()).host}` } catch (_e) { return '' }
}

// The name after the address changed: an empty name, or one this page made
// from the earlier address, follows the new one. A name the person typed stays.
export function followName(name, oldAddress, newAddress) {
  const current = String(name || '')
  if (current !== '' && current !== defaultName(oldAddress)) return current
  return defaultName(newAddress)
}

// The fields this page adds to a binding: its form values, the request body
// they make, and whether they allow saving. One connection holds one server.
// There is no write mode: the add-on only reads.
export const extraForm = (c) => ({ server_text: (c.resources || [])[0] || '' })
export const extraBody = (form) => {
  const a = composeServerKey(form.server_text)
  return { resources: a ? [a] : [] }
}
export const extraValid = (form) => String(form.server_text || '').trim() !== '' && !serverIssue(form.server_text)

// True for an address that sends the token without encryption.
export const isPlainHttp = (address) => /^http:\/\//i.test(String(address || '').trim())
