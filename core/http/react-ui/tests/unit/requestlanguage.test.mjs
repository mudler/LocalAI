import test from 'node:test'
import assert from 'node:assert/strict'
import { LANGUAGE_HEADER, languageHeaders, requestLanguage, setRequestLanguage } from '../../src/utils/requestLanguage.js'

test('the interface language goes on the requests while one is set, and only then', () => {
  setRequestLanguage('')
  assert.deepEqual(languageHeaders({ a: '1' }), { a: '1' })
  setRequestLanguage('it')
  const h = { 'Content-Type': 'application/json' }
  assert.deepEqual(languageHeaders(h), { 'Content-Type': 'application/json', [LANGUAGE_HEADER]: 'it' })
  assert.equal(LANGUAGE_HEADER in h, false, 'the caller\'s headers are not changed')
  setRequestLanguage('pt-BR')
  assert.equal(requestLanguage(), 'pt-BR')
  setRequestLanguage('')
})

test('a value that is not a language tag is never sent', () => {
  for (const bad of ['', 'x', 'italiano!', 'it\nX-Evil: 1', 'a'.repeat(40), null, undefined, 7]) {
    setRequestLanguage('it')
    setRequestLanguage(bad)
    assert.equal(requestLanguage(), '', `refused ${JSON.stringify(bad)}`)
    assert.deepEqual(languageHeaders(), {})
  }
})
