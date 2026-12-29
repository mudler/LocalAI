// This machine of a worker pool is the first row of the roster, with the
// columns of a worker and nothing that acts on a node.
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { jsxServer } from './ssrjsx.mjs'

const GB = 1024 ** 3
const machine = { id: 'local', local: true, name: 'This machine', node_type: 'backend', status: 'healthy', total_ram: 16 * GB, available_ram: 8 * GB }
const worker = { id: 'w1', name: 'worker-1', node_type: 'backend', status: 'healthy', total_ram: 32 * GB, available_ram: 16 * GB }

async function roster(props) {
  const server = await jsxServer({
    'react-router-dom': `
      import React from 'react'
      export const Link = ({ to, children, ...rest }) => React.createElement('a', { href: to, ...rest }, children)`,
  })
  try {
    const { default: WorkerRoster } = await server.ssrLoadModule('/src/components/swarm/WorkerRoster.jsx')
    return renderToStaticMarkup(React.createElement(WorkerRoster, {
      rows: [worker], reasons: new Map(), selectedIds: new Set(), onSelectionChange() {}, groupBy: 'none', modelsByNode: null, now: Date.now(), ...props,
    }))
  } finally {
    await server.close()
  }
}

test('roster: this machine leads the list and cannot be selected', async () => {
  const html = await roster({ local: machine })
  assert.ok(html.indexOf('data-testid="this-machine-row"') < html.indexOf('data-entity="worker-1"'))
  assert.match(html, /href="\/app\/nodes\?view=machine"/)
  // Select all on the page, and the one worker.
  assert.equal(html.match(/type="checkbox"/g).length, 2)
})

test('roster: without a pool there is no row for this machine', async () => {
  assert.doesNotMatch(await roster({}), /this-machine-row/)
})
