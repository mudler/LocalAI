import test from 'node:test'
import assert from 'node:assert/strict'
import { editedOf, fieldsOf, sortApprovals, titleOf } from '../../src/utils/approvals.js'

test('approvals: a text is edited as text, anything else as JSON', () => {
  const fs = fieldsOf({ text: 'hi', n: 2, tags: ['a'] })
  assert.deepEqual(fs.map(f => [f.key, f.json]), [['text', false], ['n', true], ['tags', true]])
  assert.equal(fs[1].text, '2')
  assert.deepEqual(fieldsOf(null), [])
  assert.deepEqual(fieldsOf(['x']), [])
})

test('approvals: an unchanged form sends no edits; a change sends every input', () => {
  const inputs = { text: 'hi', n: 2 }
  const fs = fieldsOf(inputs)
  assert.deepEqual(editedOf(fs, inputs), { edited: undefined })
  const changed = fs.map(f => (f.key === 'text' ? { ...f, text: 'hello' } : f))
  assert.deepEqual(editedOf(changed, inputs), { edited: { text: 'hello', n: 2 } })
  const bad = fs.map(f => (f.key === 'n' ? { ...f, text: '{' } : f))
  assert.deepEqual(editedOf(bad, inputs), { error: 'n' })
})

test('approvals: the requests one can answer come first, then the oldest', () => {
  const list = sortApprovals([
    { id: 'c', can_answer: false, created: '2026-12-01T00:00:00Z' },
    { id: 'b', can_answer: true, created: '2026-12-02T00:00:00Z' },
    { id: 'a', can_answer: true, created: '2026-12-01T00:00:00Z' },
  ])
  assert.deepEqual(list.map(a => a.id), ['a', 'b', 'c'])
  assert.equal(titleOf({ step_title: 'Post', tool: 't' }), 'Post')
  assert.equal(titleOf({ tool: 'addon__mail__send' }), 'addon__mail__send')
  assert.equal(titleOf({ step_id: 's1' }), 's1')
})
