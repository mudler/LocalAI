import test from 'node:test'
import assert from 'node:assert/strict'
import { composeServerKey, defaultName, extraBody, extraForm, extraValid, followName, isPlainHttp, MAX_SERVER, paperlessSecret, serverIssue, tokenProblem } from '../src/server.js'
import { canSave, connectorPayload, emptyConnector } from '../../../internal/connector-ui/src/connector.js'
import en from '../src/i18n/paperless.en.json' with { type: 'json' }
import de from '../src/i18n/paperless.de.json' with { type: 'json' }

test('paperless: a token with a space, a quote or a backslash is refused, and nothing typed keeps the saved one', () => {
  assert.equal(tokenProblem({}), '')
  assert.equal(tokenProblem({ token: '' }), '')
  assert.equal(tokenProblem({ token: '0123456789abcdef0123456789abcdef01234567' }), '')
  assert.equal(tokenProblem({ token: 'a b' }), 'tokenSpace')
  assert.equal(tokenProblem({ token: 'a"b' }), 'tokenSpace')
  assert.equal(tokenProblem({ token: 'a\\b' }), 'tokenSpace')
  assert.equal(tokenProblem({ token: 'a\u0001b' }), 'tokenSpace')
  assert.equal(paperlessSecret({ token: ' abc ' }), 'abc')
  assert.equal(paperlessSecret({ token: 'a b' }), '')
  assert.equal(paperlessSecret({}), '')
})

test('paperless: an https address with a host, port and path prefix is accepted', () => {
  assert.equal(serverIssue('https://paperless.example'), '')
  assert.equal(serverIssue('https://paperless.example/'), '')
  assert.equal(serverIssue('https://home.example:8443/paperless'), '')
  assert.equal(serverIssue('  https://paperless.example  '), '')
  assert.equal(serverIssue(''), '', 'an untouched form shows no error; extraValid asks for the address')
})

test('paperless: a plain http address is allowed, and the page warns about it', () => {
  assert.equal(serverIssue('http://192.168.1.20:8000'), '')
  assert.equal(isPlainHttp('http://192.168.1.20:8000'), true)
  assert.equal(isPlainHttp('HTTP://paperless.lan'), true)
  assert.equal(isPlainHttp('https://paperless.example'), false)
  assert.equal(isPlainHttp(''), false)
  assert.ok(en.httpNote.includes('plain text'))
})

test('paperless: anything the add-on would refuse is refused on the page', () => {
  assert.equal(serverIssue('paperless.example'), 'serverShape')
  assert.equal(serverIssue('not an address'), 'serverShape')
  assert.equal(serverIssue('https://paper less.example'), 'serverShape')
  assert.equal(serverIssue('https://paperless.example\\docs'), 'serverShape')
  assert.equal(serverIssue('ftp://paperless.example'), 'serverScheme')
  assert.equal(serverIssue('file:///etc/passwd'), 'serverScheme')
  assert.equal(serverIssue('javascript:alert(1)'), 'serverScheme')
  assert.equal(serverIssue('https://u:p@paperless.example'), 'serverUser')
  assert.equal(serverIssue('https://u@paperless.example'), 'serverUser')
  assert.equal(serverIssue('https://paperless.example/?token=x'), 'serverQuery')
  assert.equal(serverIssue('https://paperless.example/#x'), 'serverQuery')
  assert.equal(serverIssue('https://paperless.example/a/../b'), 'serverPath')
  assert.equal(serverIssue('https://paperless.example//b'), 'serverPath')
  assert.equal(serverIssue('https://paperless.example/a%2fb'), 'serverPath')
  assert.equal(serverIssue('https://paperless.example/päper'), 'serverPath')
  assert.equal(serverIssue('https://' + 'a'.repeat(MAX_SERVER) + '.example'), 'serverLong')
})

test('paperless: every problem the page can name has words in English and German', () => {
  for (const key of ['serverShape', 'serverScheme', 'serverUser', 'serverQuery', 'serverPath', 'serverLong', 'tokenSpace', 'httpNote']) {
    assert.ok(en[key], `en ${key}`)
    assert.ok(de[key], `de ${key}`)
    assert.notEqual(de[key], en[key], `de ${key} is translated`)
  }
  assert.ok(de.setup.step3 && de.setup.account)
})

test('paperless: the entry the host lists is the address without a trailing slash', () => {
  assert.equal(composeServerKey(' https://paperless.example/ '), 'https://paperless.example')
  assert.equal(composeServerKey('https://home.example/paperless//'), 'https://home.example/paperless')
  assert.equal(composeServerKey(''), '')
})

test('paperless: the name follows the address until the person types one', () => {
  assert.equal(defaultName('https://paperless.example'), 'Paperless: paperless.example')
  assert.equal(defaultName('nope'), '')
  assert.equal(followName('', '', 'http://a.example:8000'), 'Paperless: a.example:8000')
  assert.equal(followName('Paperless: a.example', 'http://a.example', 'http://b.example'), 'Paperless: b.example')
  assert.equal(followName('Office', 'http://a.example', 'http://b.example'), 'Office')
})

test('paperless: one server rides in the request, the token only when typed, and a saved one reads back', () => {
  const form = { ...emptyConnector(), name: 'Home', agent_id: 'a', token: 'k1', ...extraForm({ resources: ['https://paperless.example'] }) }
  assert.equal(form.server_text, 'https://paperless.example')
  const body = connectorPayload(form, 'paperless', paperlessSecret(form), { enabled: false, accept_any: false, ...extraBody(form) })
  assert.equal(body.kind, 'paperless')
  assert.equal(body.token, 'k1')
  assert.deepEqual(body.resources, ['https://paperless.example'])
  assert.equal('write_mode' in body, false, 'the add-on only reads, so the page sends no write mode')
  // Round trip: what the page saved reads back into the same form.
  assert.deepEqual(extraForm({ resources: body.resources }), { server_text: 'https://paperless.example' })
  assert.deepEqual(extraForm({}), { server_text: '' })
  // An edit without a typed token keeps the saved one: the request holds no token.
  const update = connectorPayload({ ...emptyConnector(), id: 'b1', name: 'Home', agent_id: 'a' }, 'paperless', '', extraBody({ server_text: 'https://paperless.example/' }))
  assert.equal('token' in update, false)
  assert.deepEqual(update.resources, ['https://paperless.example'])
  assert.deepEqual(extraBody({ server_text: '  ' }).resources, [])
  assert.equal(extraValid({ server_text: '' }), false)
  assert.equal(extraValid({ server_text: 'nope' }), false)
  assert.equal(extraValid({ server_text: 'https://u@paperless.example' }), false)
  assert.equal(extraValid({ server_text: 'http://paperless.lan:8000' }), true)
  assert.equal(extraValid({ server_text: 'https://paperless.example' }), true)
  assert.equal(canSave(form, false, true, null, true), true)
})
