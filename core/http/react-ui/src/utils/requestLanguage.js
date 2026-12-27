// The language of the interface, sent with the requests of the page so that the
// server can write the words that reach the person (the notes an add-on tool
// gets, such as an undo summary) in it. The browser's own Accept-Language is
// the fallback and can differ from the language the person chose here.
//
// The header is a hint for words and decides nothing on the server.

export const LANGUAGE_HEADER = 'X-LocalAI-Language'

// A BCP 47 tag the server accepts: a two or three letter language and up to
// three subtags (the pattern of the server's contract.ValidLanguageTag).
const TAG = /^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$/

let current = ''

// setRequestLanguage sets the language that every request carries; a value that
// is not a tag clears it.
export function setRequestLanguage(tag) {
  current = typeof tag === 'string' && tag.length <= 35 && TAG.test(tag) ? tag : ''
}

export function requestLanguage() {
  return current
}

// languageHeaders adds the header to headers (a plain object) when a language is
// set. It returns a new object and leaves the argument alone.
export function languageHeaders(headers = {}) {
  if (!current) return headers
  return { ...headers, [LANGUAGE_HEADER]: current }
}
