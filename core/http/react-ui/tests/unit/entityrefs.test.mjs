// SPDX-License-Identifier: MIT
// Who gets a link to a model or a worker, and what the model's row menu offers.
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'
import React from 'react'
import { renderToString } from 'react-dom/server'
import { modelPath, workerPath } from '../../src/utils/entityLinks.js'
import { fromState } from '../../src/utils/editorNav.js'
import { modelMenuItems } from '../../src/components/entity/modelActions.js'

function compile(name, isAdmin) {
  const source = readFileSync(new URL(`../../src/components/entity/${name}.jsx`, import.meta.url), 'utf8')
  const scope = {
    React, modelPath, workerPath, fromState, resetWalk: () => {},
    useAuth: () => ({ isAdmin }), useLocation: () => ({ pathname: '/app/scheduling', search: '' }),
    Link: ({ to, state, children, ...rest }) => React.createElement('a', { href: to, ...rest }, children),
  }
  const code = ts.transpileModule(source.replace(/^import .*\n/gm, '').replace('export default function', 'function'), {
    compilerOptions: { jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None }, fileName: `${name}.jsx`,
  }).outputText
  return new Function(...Object.keys(scope), `${code}; return ${name}`)(...Object.values(scope))
}

test('entity references: an admin gets links, anyone else plain text', () => {
  for (const [name, props, href] of [
    ['ModelRef', { name: 'org/m' }, '/app/models/org%2Fm'],
    ['WorkerRef', { id: 'n1', name: 'gpu-1' }, '/app/nodes/n1'],
  ]) {
    const admin = renderToString(React.createElement(compile(name, true), props))
    assert.match(admin, new RegExp(`<a href="${href}"`))
    const other = renderToString(React.createElement(compile(name, false), props))
    assert.doesNotMatch(other, /<a|href/)
    assert.match(other, new RegExp(`>${props.name}<`))
  }
})

const menu = options => {
  const went = []
  const items = modelMenuItems({
    name: 'm', t: key => key, navigate: (to, opts) => went.push([to, opts.state.from]),
    location: { pathname: '/app/nodes/n1', search: '?tab=logs' }, ...options,
  })
  return { items, went, keys: items.map(item => (item.divider ? '-' : item.key)) }
}
const stop = { key: 'stop', onClick: () => {} }

test('model menu: open and edit for an admin, with a way back', () => {
  const { items, went, keys } = menu({ isAdmin: true, onLogs: () => {}, stops: [stop], after: [{ key: 'delete-rule' }] })
  assert.deepEqual(keys, ['open', 'edit', 'logs', '-', 'stop', '-', 'delete-rule'])
  items[0].onClick()
  items[1].onClick()
  assert.deepEqual(went, [['/app/models/m', '/app/nodes/n1?tab=logs'], ['/app/model-editor/m', '/app/nodes/n1?tab=logs']])
})

test('model menu: no admin pages for anyone else and no stray divider', () => {
  assert.deepEqual(menu({ isAdmin: false, onLogs: () => {} }).keys, ['logs'])
  assert.deepEqual(menu({ isAdmin: false, stops: [stop] }).keys, ['stop'])
})
