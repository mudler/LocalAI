import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { jsxServer } from './ssrjsx.mjs'
import {
  POOL_WAYS, hostCommandOf, isLoopbackUrl, localOperatorRefusal, mintBody, needsToken, registerUrlOf,
} from '../../src/utils/addWorker.js'

// The sentences of the server (core/http/routes/cluster.go), as it sends them.
const MINT_REFUSAL = 'authentication is off, so a join token can be made only on the machine that runs LocalAI, without a proxy. '
  + "Run this there: curl -X POST http://127.0.0.1:8080/api/cluster/join-tokens -H 'Content-Type: application/json' -d '{}' "
  + '(or open the web UI there at http://127.0.0.1:8080). To make join tokens from another machine, turn on authentication (LOCALAI_AUTH=true)'
const APPROVE_REFUSAL = 'authentication is off, so a worker can be approved only on the machine that runs LocalAI, without a proxy. '
  + 'Run this there: curl -X POST http://127.0.0.1:8080/api/nodes/<id>/approve '
  + '(or open the web UI there at http://127.0.0.1:8080). To approve workers from another machine, turn on authentication (LOCALAI_AUTH=true)'

test('worker pool: a pool has one connection, a WebSocket, and its token carries only that route', () => {
  assert.deepEqual(POOL_WAYS, ['websocket'])
  assert.equal(needsToken(POOL_WAYS), true)
  assert.deepEqual(mintBody({ ways: POOL_WAYS, uses: 1, ttl: 600 }), { ttl_seconds: 600, uses: 1, routes: ['websocket'] })
})

test('worker pool: the host command is read out of the refusal of the server', () => {
  assert.equal(hostCommandOf(MINT_REFUSAL), "curl -X POST http://127.0.0.1:8080/api/cluster/join-tokens -H 'Content-Type: application/json' -d '{}'")
  assert.equal(hostCommandOf(APPROVE_REFUSAL), 'curl -X POST http://127.0.0.1:8080/api/nodes/<id>/approve')
  assert.equal(hostCommandOf('forbidden'), '')
  assert.equal(hostCommandOf(undefined), '')
})

test('worker pool: only a 403 is a refusal, and an approval names its worker in the command', () => {
  assert.equal(localOperatorRefusal(Object.assign(new Error('boom'), { status: 500 })), null)
  assert.equal(localOperatorRefusal(null), null)
  const mint = localOperatorRefusal(Object.assign(new Error(MINT_REFUSAL), { status: 403 }))
  assert.equal(mint.message, MINT_REFUSAL)
  assert.match(mint.command, /^curl -X POST http:\/\/127\.0\.0\.1:8080\/api\/cluster\/join-tokens/)
  const approve = localOperatorRefusal(Object.assign(new Error(APPROVE_REFUSAL), { status: 403 }), 'node-7')
  assert.equal(approve.command, 'curl -X POST http://127.0.0.1:8080/api/nodes/node-7/approve')
  // A 403 of another kind (a user who is not an admin) keeps its message and has no command.
  assert.deepEqual(localOperatorRefusal(Object.assign(new Error('admin required'), { status: 403 })), { message: 'admin required', command: '' })
})

test('worker pool: the address of a command is read from the environment form, and a loopback one is told apart', () => {
  const commands = { manual: "LOCALAI_REGISTER_TO='http://127.0.0.1:8080' LOCALAI_JOIN_TOKEN='abc' LOCALAI_WORKER_ROUTES='websocket' local-ai worker" }
  assert.equal(registerUrlOf(commands), 'http://127.0.0.1:8080')
  assert.equal(registerUrlOf(null), '')
  for (const url of ['http://127.0.0.1:8080', 'http://localhost:8080', 'http://[::1]:8080', 'https://127.1.2.3']) assert.equal(isLoopbackUrl(url), true, url)
  for (const url of ['http://192.168.1.10:8080', 'https://ai.example.com', 'http://127.0.0.1.example.com', '', 'not a url']) assert.equal(isLoopbackUrl(url), false, url)
})

test('worker pool: the Workers entry shows in the machine group only once the server says the pool is on', async () => {
  const { operateHub, resolveTabs, visibleItems } = await import('../../src/components/hub/hubConfig.js')
  const auth = features => ({ isAdmin: true, authEnabled: false, hasFeature: () => true, features })
  const labels = features => {
    const { tabs } = resolveTabs(operateHub, auth(features), '/app/nodes')
    return tabs.filter(tab => tab.id === 'machine').flatMap(tab => visibleItems(tab, auth(features)).filter(item => item.path === '/app/nodes').map(item => item.labelKey))
  }
  assert.deepEqual(labels({ distributed: false, worker_pool: false }), ['items.thisMachine'])
  assert.deepEqual(labels({ distributed: false, worker_pool: true }), ['items.nodes'])
  // Before /api/features answers, neither entry shows, so the bar does not jump.
  assert.deepEqual(labels({}), [])
})

const server = await jsxServer({
  '../../utils/api': 'export const clusterApi = {}, nodesApi = {}, p2pNetApi = {}',
  '../ImageSelector': 'export const useImageSelector = () => ({ option: "", dev: false, options: [], selected: "", setSelected: () => {} })',
  '../p2p/P2PTabs': 'export const P2P_SETTINGS_PATH = "/app/p2p"',
  '../p2p/InviteRelayConsent': 'export default () => null',
  '../Icon': 'export default () => null',
  '../../utils/clipboard': 'export const copyToClipboard = async () => true',
})
const { default: LocalOperatorRefusal } = await server.ssrLoadModule('/src/components/swarm/LocalOperatorRefusal.jsx')
const { CommandStep } = await server.ssrLoadModule('/src/components/swarm/AddWorkerSteps.jsx')
test.after(() => server.close())

const mintRefusal = { message: MINT_REFUSAL, command: hostCommandOf(MINT_REFUSAL) }

test('LocalOperatorRefusal: shows the message of the server and the command for the host', () => {
  const html = renderToStaticMarkup(React.createElement(LocalOperatorRefusal, { refusal: mintRefusal }))
  assert.match(html, /data-testid="local-operator-refusal"/)
  assert.match(html, /authentication is off, so a join token can be made only on the machine that runs LocalAI/)
  assert.match(html, /add\.refused\.title/)
  assert.match(html, /add\.refused\.onHost/)
  assert.match(html, /http:\/\/127\.0\.0\.1:8080\/api\/cluster\/join-tokens/)
  assert.doesNotMatch(html, /refusal-retry/)
})

test('LocalOperatorRefusal: a retry button only when there is something to retry, and no command block without a command', () => {
  assert.match(renderToStaticMarkup(React.createElement(LocalOperatorRefusal, { refusal: mintRefusal, onRetry: () => {} })), /refusal-retry/)
  const bare = renderToStaticMarkup(React.createElement(LocalOperatorRefusal, { refusal: { message: 'admin required', command: '' } }))
  assert.match(bare, /admin required/)
  assert.doesNotMatch(bare, /command-block/)
  assert.equal(renderToStaticMarkup(React.createElement(LocalOperatorRefusal, { refusal: null })), '')
})

const step = (token, pool = true) => renderToStaticMarkup(React.createElement(CommandStep, {
  settings: null, ways: POOL_WAYS, token, invite: {}, uses: 1, onUses() {}, ttl: 600, onTtl() {}, onBack() {}, onNext() {}, pool,
}))
const minted = {
  id: 't1', token: 'SECRETTOKEN123456', expires_at: new Date(Date.now() + 600000).toISOString(), max_uses: 1, routes: ['websocket'],
  commands: {
    install_script: "curl -fsSL 'http://127.0.0.1:8080/join.sh?token=SECRETTOKEN123456' | sudo sh", docker: 'docker run', docker_compose: 'x', kubernetes: 'y',
    manual: "LOCALAI_REGISTER_TO='http://127.0.0.1:8080' LOCALAI_JOIN_TOKEN='SECRETTOKEN123456' local-ai worker",
  },
}

test('CommandStep on a pool: a refused mint shows the refusal and not the generic failure', () => {
  const html = step({ status: 'error', minted: null, error: MINT_REFUSAL, errorStatus: 403, mintAgain() {} })
  assert.match(html, /data-testid="local-operator-refusal"/)
  assert.doesNotMatch(html, /data-testid="mint-error"/)
  assert.match(html, /add\.pool\.attach/)
  // No choice of connections and no way back to one on a pool.
  assert.doesNotMatch(html, /add-change|add-back/)
})

test('CommandStep on a pool: another failure keeps the generic message', () => {
  const html = step({ status: 'error', minted: null, error: 'could not mint a join token', errorStatus: 500, mintAgain() {} })
  assert.match(html, /data-testid="mint-error"/)
  assert.doesNotMatch(html, /local-operator-refusal/)
})

test('CommandStep on a pool: the token is hidden on the page and a loopback address is flagged', () => {
  const html = step({ status: 'ready', minted, error: '', errorStatus: 0, mintAgain() {} })
  assert.match(html, /data-testid="pool-loopback-note"/)
  assert.doesNotMatch(html, /SECRETTOKEN123456/)
  assert.doesNotMatch(html, /weights/)
})

test('CommandStep outside a pool keeps its choice of connections and no loopback note', () => {
  const html = step({ status: 'ready', minted, error: '', errorStatus: 0, mintAgain() {} }, false)
  assert.match(html, /add-change/)
  assert.match(html, /add-back/)
  assert.doesNotMatch(html, /pool-loopback-note/)
})

// The placement setting points at the step that adds a worker when none is connected.
async function placementWorkers({ features, nodes }) {
  const placement = await jsxServer({
    'react-router-dom': `
      import React from 'react'
      export const Link = ({ to, children, ...rest }) => React.createElement('a', { href: to, ...rest }, children)
      export const useOutletContext = () => (${JSON.stringify(features)} ? { features: ${JSON.stringify(features)} } : undefined)`,
    '../../hooks/useSwarm': `export const useNodeList = () => ({ nodes: ${JSON.stringify(nodes)}, status: 'ready' })`,
  })
  try {
    const { default: PlacementWorkers } = await placement.ssrLoadModule('/src/components/settings/PlacementWorkers.jsx')
    return renderToStaticMarkup(React.createElement(PlacementWorkers))
  } finally {
    await placement.close()
  }
}

test('PlacementWorkers: with no worker on a pool the link adds one', async () => {
  const html = await placementWorkers({ features: { worker_pool: true }, nodes: [] })
  assert.match(html, /href="\/app\/nodes\/add"/)
  assert.match(html, /localMachine\.addWorker/)
})

test('PlacementWorkers: a pool with a worker, and any install without a pool, keep the link to the workers', async () => {
  const worker = [{ id: 'n1', node_type: 'backend', status: 'healthy' }]
  assert.match(await placementWorkers({ features: { worker_pool: true }, nodes: worker }), /href="\/app\/nodes"/)
  const empty = await placementWorkers({ features: { worker_pool: false, distributed: true }, nodes: [] })
  assert.match(empty, /href="\/app\/nodes"/)
  assert.doesNotMatch(empty, /nodes\/add/)
  assert.doesNotMatch(await placementWorkers({ features: null, nodes: [] }), /nodes\/add/)
})
