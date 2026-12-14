import test from 'node:test'
import assert from 'node:assert/strict'
import { checkHost, hostEntries, hostsValue, MAX_ALLOWED_HOSTS } from '../../src/utils/egressHosts.js'
import { displayValue, runChecks, payloadFor } from '../../src/utils/settingsPending.js'
import { FIELD_BY_KEY } from '../../src/utils/settingsSchema.js'

const FIELD = FIELD_BY_KEY.chats_egress_allowed_hosts

test('allowed hosts: an entry is written lower case, in punycode, with the port it pins', () => {
  assert.deepEqual(checkHost('API.Example.com.'), { entry: 'api.example.com' })
  assert.deepEqual(checkHost('git.example.org:8443'), { entry: 'git.example.org:8443' })
  assert.deepEqual(checkHost('bücher.example'), { entry: 'xn--bcher-kva.example' })
  assert.deepEqual(checkHost('93.184.216.34'), { entry: '93.184.216.34' })
})

test('allowed hosts: what is not an exact host name is refused with a reason', () => {
  const reason = (v, o) => checkHost(v, o).error
  assert.equal(reason('foo*.example.com'), 'wildcard')
  assert.equal(reason('https://example.com'), 'shape')
  assert.equal(reason('example.com/path'), 'shape')
  assert.equal(reason('user@example.com'), 'shape')
  assert.equal(reason('bad host'), 'shape')
  assert.equal(reason('example.com:ssh'), 'port')
  assert.equal(reason('example.com:22'), 'port')
  assert.equal(reason('example.com:70000'), 'port')
  assert.equal(reason('0x7f.1'), 'numeric')
  assert.equal(reason('127.1'), 'numeric')
  assert.equal(reason(''), 'empty')
})

test('allowed hosts: a private literal needs the private switch', () => {
  for (const v of ['10.0.0.5', '127.0.0.1', '169.254.1.1', '192.168.1.9:8080', 'localhost', 'x.localhost', '[::1]']) {
    assert.equal(checkHost(v).error, 'private', v)
  }
  assert.deepEqual(checkHost('10.0.0.5', { allowPrivate: true }), { entry: '10.0.0.5' })
  assert.deepEqual(checkHost('[fd00::1]:8080', { allowPrivate: true }), { entry: '[fd00::1]:8080' })
})

test('allowed hosts: no duplicates and at most 64', () => {
  assert.equal(checkHost('a.example', { existing: ['a.example'] }).error, 'duplicate')
  assert.equal(checkHost('a.example:80', { existing: ['a.example'] }).entry, 'a.example:80')
  const full = Array.from({ length: MAX_ALLOWED_HOSTS }, (_, i) => `h${i}.example`)
  assert.equal(checkHost('more.example', { existing: full }).error, 'full')
})

test('allowed hosts: the setting is a comma list the page reads and writes', () => {
  assert.deepEqual(hostEntries(' a.example, ,b.example:8443 '), ['a.example', 'b.example:8443'])
  assert.equal(hostsValue(['a.example', 'b.example:8443']), 'a.example, b.example:8443')
  assert.equal(displayValue(FIELD, ''), 'empty')
  assert.equal(displayValue(FIELD, 'a.example'), '1 host')
  assert.equal(displayValue(FIELD, 'a.example, b.example'), '2 hosts')
  assert.deepEqual(payloadFor([{ field: FIELD }], { chats_egress_allowed_hosts: 'a.example, b.example' }), { chats_egress_allowed_hosts: 'a.example, b.example' })
})

test('allowed hosts: Apply stops on an entry the server would refuse', () => {
  const change = (to) => [{ field: FIELD, from: '', to }]
  const errors = (to, draft = {}) => runChecks(change(to), {}, draft).filter(c => c.level === 'error')
  assert.equal(errors('a.example, b.example:8443').length, 0)
  assert.equal(errors('*.example.com').length, 0)
  assert.equal(errors('10.0.0.5').length, 1)
  assert.equal(errors('10.0.0.5', { chats_egress_allow_private: true }).length, 0)
})

test('allowed hosts: public IPv4 and IPv6 addresses are accepted, with or without a port', () => {
  assert.deepEqual(checkHost('93.184.216.34:8443'), { entry: '93.184.216.34:8443' })
  assert.deepEqual(checkHost('2606:2800:220:1::1'), { entry: '[2606:2800:220:1::1]' })
  assert.deepEqual(checkHost('[2606:2800:220:1::1]'), { entry: '[2606:2800:220:1::1]' })
  assert.deepEqual(checkHost('[2606:2800:220:1::1]:8443'), { entry: '[2606:2800:220:1::1]:8443' })
  assert.equal(checkHost('2606:2800:220:1::1::2').error, 'shape')
  assert.equal(checkHost('[2606:2800:220:1::1]:22').error, 'port')
})

test('allowed hosts: the private IPv6 classes still need the private switch', () => {
  for (const v of ['[::1]', '[fd00::1]:8080', '[fe80::1]', '[::ffff:10.0.0.5]', '[2001:db8::1]']) {
    assert.equal(checkHost(v).error, 'private', v)
    assert.ok(checkHost(v, { allowPrivate: true }).entry, v)
  }
  assert.deepEqual(checkHost('[::ffff:93.184.216.34]'), { entry: '[::ffff:93.184.216.34]' })
})

test('allowed hosts: a metadata or unspecified address is never accepted', () => {
  for (const v of ['169.254.169.254', '169.254.169.254:80', '0.0.0.0', '[fd00:ec2::254]', '::', '169.254.169.254/32']) {
    for (const allowPrivate of [false, true]) assert.equal(checkHost(v, { allowPrivate }).error, 'metadata', `${v} ${allowPrivate}`)
  }
})

test('allowed hosts: an address range is accepted, cut to its prefix, and private ranges need the switch', () => {
  assert.deepEqual(checkHost('93.184.216.99/24'), { entry: '93.184.216.0/24' })
  assert.deepEqual(checkHost('93.184.216.0/24:8443'), { entry: '93.184.216.0/24:8443' })
  assert.deepEqual(checkHost('2606:2800:220::/48'), { entry: '2606:2800:220::/48' })
  assert.deepEqual(checkHost('[2606:2800:220::/48]:8443'), { entry: '[2606:2800:220::/48]:8443' })
  assert.equal(checkHost('10.0.0.0/8').error, 'private')
  assert.deepEqual(checkHost('10.0.0.0/8', { allowPrivate: true }), { entry: '10.0.0.0/8' })
  assert.equal(checkHost('[fd00::/8]:443').error, 'private')
  for (const v of ['93.184.216.0/0', '93.184.216.0/33', '2606:2800:220::/129']) assert.equal(checkHost(v).error, 'range', v)
  for (const v of ['example.com/24', '93.184.216/24', 'https://93.184.216.0/24']) assert.ok(checkHost(v).error, v)
  assert.equal(checkHost('93.184.216.1/24', { existing: ['93.184.216.0/24'] }).error, 'duplicate')
})
