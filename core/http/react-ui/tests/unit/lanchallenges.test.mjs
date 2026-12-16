import test from 'node:test'
import assert from 'node:assert/strict'
import { challenges, sameChallenge } from '../../src/components/p2p/lanChallenges.js'

const peer = { peer_id: 'peer', session_id: 'session', words: ['amber', 'canal', 'dune', 'echo'] }

test('LAN pairing requires enabled discovery and a complete comparison', () => {
  assert.deepEqual(challenges({ enabled: false, peers: [peer] }), [])
  assert.deepEqual(challenges({ enabled: true, peers: null }), [])
  const peers = [peer, { ...peer, peer_id: '' }, { ...peer, session_id: '' },
    { ...peer, words: 'amber canal dune echo' }, { ...peer, words: peer.words.slice(1) },
    { ...peer, words: ['amber', 'canal', ' ', 'echo'] }]
  assert.deepEqual(challenges({ enabled: true, peers }), [peer])
})

test('an open dialog remains bound to one peer, session and ordered phrase', () => {
  assert.equal(sameChallenge(peer, { ...peer, approved: true }), true)
  assert.equal(sameChallenge(peer, { ...peer, peer_id: 'other' }), false)
  assert.equal(sameChallenge(peer, { ...peer, session_id: 'other' }), false)
  assert.equal(sameChallenge(peer, { ...peer, words: [...peer.words].reverse() }), false)
})
