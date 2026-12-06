// The owner parses the root, fingerprints its original bytes and canonicalizes
// the scope. Reject accidental secret uploads before they leave the browser.
export const maxRootBytes = 256 * 1024
export async function rootBase64(file) {
  if (!file?.size || file.size > maxRootBytes) throw new Error('root')
  const bytes = new Uint8Array(await file.arrayBuffer())
  const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  const doc = JSON.parse(text)
  if (/private key/i.test(text) || !doc?.mediaType?.startsWith('application/vnd.dev.sigstore.trustedroot+json;')) throw new Error('root')
  // Avoid spreading a whole document onto the JS call stack.
  let binary = ''
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(binary)
}

export const digestHex = value => String(value || '').trim().toLowerCase().replace(/^sha256:/, '')
export function fingerprintMatches(expected, actual) {
  return /^[a-f0-9]{64}$/.test(digestHex(actual)) && digestHex(expected) === digestHex(actual)
}

export const publishersPath = '/api/addons/trusted-publishers'
export const publisherHeaders = (subject = 'trusted-publishers') => ({ 'X-LocalAI-Confirm': subject })

export function publisherError(error, fallback) {
  if (error.status === 401) return 'errors.auth'
  if (error.status === 403) return 'recovery.errors.denied'
  if (error.status === 409) return 'publisher.stale'
  if (error.type === 'fingerprint_mismatch') return 'publisher.mismatch'
  if (error.type === 'invalid_publisher') return 'publisher.previewFailed'
  return fallback
}
