// The setup page an add-on holds: when the home page sends an administrator
// there, and when it does not.
import test from 'node:test'
import assert from 'node:assert/strict'
import { approvalTarget, approvedAddons, homeSetupAction, noteApproval, setApprovalUser, setupTarget, trackApprovals, userMoved } from '../../src/utils/setupPage.js'

const setup = { addonId: 'fixture-distro', path: '/app/addons/fixture-distro/welcome', pending: true, available: true }
const action = (over = {}, ctx = {}) => homeSetupAction({ setup: { ...setup, ...over }, redirected: false, skipped: false, intent: false, ...ctx })

test('setup page: the home page opens it once, then only says it is not finished', () => {
  assert.equal(action(), 'redirect')
  assert.equal(action({}, { redirected: true }), 'unfinished')
  assert.equal(action({}, { intent: true }), 'unfinished')
  assert.equal(action({ pending: false }), 'none')
  assert.equal(action({}, { skipped: true }), 'none')
  assert.equal(action({ available: false }), 'unavailable')
  assert.equal(action({ available: false }, { redirected: true }), 'unavailable')
  assert.equal(homeSetupAction({ setup: null }), 'none')
})

test('setup page: only a page of the add-on it names is opened', () => {
  assert.equal(setupTarget(setup), setup.path)
  for (const path of [
    'https://elsewhere.example/', '//elsewhere.example', '/app/addons/other/welcome', '/app/settings',
    '/app/addons/fixture-distro/../other', '/app/addons/fixture-distro/welcome/more', '/app/addons/fixture-distro/welcome?x=1', '',
  ]) {
    assert.equal(setupTarget({ ...setup, path }), '', path)
    assert.equal(action({ path }), 'none', path)
  }
  assert.equal(setupTarget({ ...setup, addonId: '..', path: '/app/addons/../welcome' }), '')
})

function tabStorage() {
  const held = new Map()
  globalThis.sessionStorage = { getItem: k => held.get(k) ?? null, setItem: (k, v) => held.set(k, String(v)), removeItem: k => held.delete(k) }
}
// A new instance of the module, as a full page load makes one.
const load = (n) => import(`../../src/utils/setupPage.js?load=${n}`)

test('setup page: the one redirect is remembered over a full page load', async () => {
  tabStorage()
  const first = await load(1)
  assert.equal(first.wasRedirected('u1', 'fixture-distro'), false)
  first.rememberRedirect('u1', 'fixture-distro')
  const next = await load(2)
  assert.equal(next.wasRedirected('u1', 'fixture-distro'), true)
  assert.equal(next.wasRedirected('u2', 'fixture-distro'), false)
  assert.equal(next.wasRedirected('u1', 'other'), false)
  delete globalThis.sessionStorage
})

test('setup page: an approved add-on is opened once it holds a page that is ready', () => {
  const approved = ['fixture-distro']
  const target = (over = {}, ctx = {}) => approvalTarget({ setup: { ...setup, ...over }, approved, redirected: false, skipped: false, ...ctx })
  assert.equal(target(), setup.path)
  assert.equal(target({ pending: false }), '')
  assert.equal(target({ available: false }), '')
  assert.equal(target({}, { approved: ['other'] }), '')
  assert.equal(target({}, { redirected: true }), '')
  assert.equal(target({}, { skipped: true }), '')
  assert.equal(target({ path: '/app/settings' }), '')
  assert.equal(approvalTarget({ setup: null, approved }), '')
})

test('setup page: only an approval the owner took is noted', async () => {
  const noted = []
  let answer = {}
  const api = trackApprovals({
    overview: () => 'untouched',
    install: async () => answer,
    queue: async () => ({ items: [{ addonId: 'a', operationId: '1', jobId: 'j' }, { addonId: 'b', operationId: '2', error: { type: 'x' } }] }),
  }, id => noted.push(id))
  assert.equal(api.overview(), 'untouched')
  await api.install({ addonId: 'one' })
  await api.queue({ items: [{ addonId: 'a', operationId: '1' }, { addonId: 'b', operationId: '2' }] })
  assert.deepEqual(noted, ['one', 'a'])
  const refusing = trackApprovals({ install: async () => { throw new Error('refused') } }, id => noted.push(id))
  await assert.rejects(refusing.install({ addonId: 'two' }))
  assert.deepEqual(noted, ['one', 'a'])
})

test('setup page: an approval waits two minutes, for its user, until the person moves on', async () => {
  const now = Date.now
  let clock = 1000
  Date.now = () => clock
  try {
    setApprovalUser('u1')
    noteApproval('a')
    assert.deepEqual(approvedAddons(), ['a'])
    setApprovalUser('u2')
    assert.deepEqual(approvedAddons(), [])
    setApprovalUser('u1')
    clock += 2 * 60 * 1000
    assert.deepEqual(approvedAddons(), [])
    noteApproval('a')
    userMoved()
    assert.deepEqual(approvedAddons(), [])
    // Gone before the owner answered: nothing waits.
    const noted = []
    let answer
    const api = trackApprovals({ install: () => new Promise(r => { answer = r }) }, id => noted.push(id))
    const sent = api.install({ addonId: 'late' })
    userMoved()
    answer({})
    await sent
    assert.deepEqual(noted, [])
  } finally {
    Date.now = now
  }
})
