import { test } from 'node:test'
import assert from 'node:assert/strict'
import { draftToSource, sourceToDraft, validateSourceDraft } from '../../src/components/catalog/catalogState.js'

const draft = (extra) => ({ kind: 'addon', id: 'team', name: 'Team', url: 'https://team.example/releases.json', enabled: true, ...extra })

test('redirect hosts are sent one per line', () => {
  assert.deepEqual(draftToSource(draft({ redirectHosts: ' cdn.example.com \n\nfiles.example.org' })).redirectHosts, ['cdn.example.com', 'files.example.org'])
})

test('a source without redirect hosts sends no field', () => {
  assert.equal('redirectHosts' in draftToSource(draft({ redirectHosts: '' })), false)
})

test('emptying the field of a source that had hosts clears them', () => {
  const editing = sourceToDraft({ id: 'team', name: 'Team', url: 'https://team.example/releases.json', redirectHosts: ['cdn.example.com'] })
  assert.equal(editing.redirectHosts, 'cdn.example.com')
  assert.deepEqual(draftToSource({ ...editing, redirectHosts: '' }).redirectHosts, [])
})

test('only plain host names are accepted, at most eight', () => {
  for (const bad of ['https://cdn.example.com', 'cdn.example.com:8443', 'cdn.example.com/x', '*.example.com', 'localhost']) {
    assert.equal(validateSourceDraft(draft({ redirectHosts: bad })).redirectHosts, 'redirectHosts', bad)
  }
  assert.equal(validateSourceDraft(draft({ redirectHosts: Array(9).fill('cdn.example.com').join('\n') })).redirectHosts, 'redirectHosts')
  assert.equal(validateSourceDraft(draft({ redirectHosts: 'CDN.example.com' })).redirectHosts, undefined)
})
