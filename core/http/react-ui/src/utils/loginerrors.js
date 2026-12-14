// Error codes the auth routes answer with that the sign-in form shows as
// translated text. Pure data, no browser.
const KNOWN_CODES = {
  user_limit_reached: 'login.errors.userLimit',
}

// The translation key for a response body that carries a known error code,
// or null when the form should show the server's own text.
export function knownAuthErrorKey(data) {
  if (!data || typeof data.error !== 'string') return null
  return KNOWN_CODES[data.error] || null
}
