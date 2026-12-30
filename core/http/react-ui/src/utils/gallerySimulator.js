// The gallery simulator takes the content of the shared config an entry's
// url: points at, because the server never fetches a loopback address. This
// finds the entries whose url: is one, so the page can ask for that content.
const LOOPBACK = /^(localhost|127(\.\d{1,3}){3}|0\.0\.0\.0|\[?::1\]?)$/i

export function isLoopbackURL(value) {
  const text = String(value || '').trim().replace(/^['"]|['"]$/g, '')
  const m = /^[a-z][a-z0-9+.-]*:\/\/(?:[^/@]*@)?(\[[^\]]*\]|[^/:?#]*)/i.exec(text)
  return !!m && LOOPBACK.test(m[1])
}

// The top level url: lines of an entry given as YAML (any list item or the
// entry itself), or the url fields of one given as JSON.
export function entryURLs(entryText) {
  const text = String(entryText || '')
  const urls = []
  for (const line of text.split('\n')) {
    const m = /^\s*(?:-\s+)?"?url"?\s*:\s*(.+?)\s*,?\s*$/.exec(line)
    if (m) urls.push(m[1].replace(/^['"]|['"]$/g, ''))
  }
  return urls
}

export function needsBaseConfig(entryText) {
  return entryURLs(entryText).some(isLoopbackURL)
}
