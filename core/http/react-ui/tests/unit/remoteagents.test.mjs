import test from 'node:test'
import assert from 'node:assert/strict'
import {
  chatRequest, isRemoteAgent, readStream, remoteAgentPath, remoteChatPath, shareRequest, shareScope, sharesOfAgent, togglePeer,
} from '../../src/utils/remoteAgents.js'

test('remote agents: the page and the proxy path are escaped', () => {
  assert.equal(remoteAgentPath({ peer_id: 'a/b', share_id: 'c d' }), '/app/agents/remote/a%2Fb/c%20d')
  assert.equal(remoteChatPath('P1', 'S1'), '/api/p2p/remote-agents/P1/S1/chat/completions')
  assert.equal(isRemoteAgent({ remote: true }), true)
  assert.equal(isRemoteAgent({ id: 'x' }), false)
})

test('remote agents: a chat request keeps the turns with text and names no model', () => {
  const body = chatRequest([
    { role: 'user', content: 'hi' },
    { role: 'assistant', content: '' },
    { role: 'assistant', content: 'oops', error: true },
    { role: 'user', content: 'again' },
  ])
  assert.deepEqual(body, { stream: true, messages: [{ role: 'user', content: 'hi' }, { role: 'user', content: 'again' }] })
  assert.equal('model' in body, false)
})

test('remote agents: the stream is read line by line and keeps a partial line', () => {
  const first = readStream('data: {"choices":[{"delta":{"content":"Hel"}}]}\n\ndata: {"choices":[{"delta":{"con')
  assert.equal(first.text, 'Hel')
  assert.equal(first.done, false)
  const second = readStream(first.rest + 'tent":"lo"}}]}\n\ndata: [DONE]\n')
  assert.equal(second.text, 'lo')
  assert.equal(second.done, true)
  assert.equal(second.rest, '')
  assert.equal(readStream('data: {"error":{"message":"gone"}}\n').error, 'gone')
  assert.equal(readStream(': keepalive\nnot data\n').text, '')
})

test('remote agents: the share dialog rows and request', () => {
  const shares = [{ id: '1', agent_id: 'a', peers: [] }, { id: '2', agent_id: 'b', peers: ['p'] }]
  assert.deepEqual(sharesOfAgent(shares, 'a').map((s) => s.id), ['1'])
  assert.equal(shareScope(shares[0]), 'all')
  assert.equal(shareScope(shares[1]), 'some')
  assert.deepEqual(shareRequest({ id: 'a', name: 'Bot' }, ['p']), { agent_id: 'a', name: 'Bot', peers: ['p'] })
  assert.deepEqual(togglePeer(['p'], 'q'), ['p', 'q'])
  assert.deepEqual(togglePeer(['p', 'q'], 'p'), ['q'])
})
