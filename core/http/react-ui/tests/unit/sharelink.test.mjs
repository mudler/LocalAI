import test from 'node:test'
import assert from 'node:assert/strict'
import { isLoopbackAddress, shareLinkAddress, withShareLinkAddress } from '../../src/utils/shareLink.js'

const link = `localai://join?v=1&u=${encodeURIComponent('http://127.0.0.1:8080')}&t=ljt_abc&e=1798453613&i=0b1c2d3e&n=${encodeURIComponent('my host')}`

test('share link: the address is the u parameter', () => {
  assert.equal(shareLinkAddress(link), 'http://127.0.0.1:8080')
})

test('share link: no link, or a link of another shape, has no address', () => {
  assert.equal(shareLinkAddress(undefined), '')
  assert.equal(shareLinkAddress(''), '')
  assert.equal(shareLinkAddress('https://example.com/?u=x'), '')
})

test('share link: replacing the address keeps every other parameter', () => {
  const next = withShareLinkAddress(link, 'http://192.0.2.10:8080')
  const before = new URLSearchParams(link.slice('localai://join?'.length))
  const after = new URLSearchParams(next.slice('localai://join?'.length))
  assert.equal(after.get('u'), 'http://192.0.2.10:8080')
  for (const key of ['v', 't', 'e', 'i', 'n']) assert.equal(after.get(key), before.get(key), key)
  assert.deepEqual([...after.keys()], [...before.keys()])
  assert.ok(next.startsWith('localai://join?'))
  assert.equal(shareLinkAddress(next), 'http://192.0.2.10:8080')
})

test('share link: an empty address or a foreign link is left as it is', () => {
  assert.equal(withShareLinkAddress(link, '  '), link)
  assert.equal(withShareLinkAddress('not a link', 'http://192.0.2.10'), 'not a link')
  assert.equal(withShareLinkAddress(undefined, 'x'), '')
})

test('share link: loopback addresses are found', () => {
  for (const address of ['http://localhost:8080', 'http://127.0.0.1:8080', 'http://127.1.2.3', 'http://[::1]:8080', 'localhost:8080', '127.0.0.1', 'HTTP://LOCALHOST']) {
    assert.equal(isLoopbackAddress(address), true, address)
  }
  for (const address of ['http://192.0.2.10:8080', 'https://example.com', 'http://1270.0.0.1', 'example.com', '', undefined]) {
    assert.equal(isLoopbackAddress(address), false, String(address))
  }
})
