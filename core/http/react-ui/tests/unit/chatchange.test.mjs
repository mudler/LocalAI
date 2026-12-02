import test from 'node:test'
import assert from 'node:assert/strict'
import { NO_CHANGE_SET, addonChange, groupAddonChanges, settledChanges, toolRefusal } from '../../src/utils/addonChange.js'

const entry = (name, doc) => `${name}: {"table":"t"}\n${typeof doc === 'string' ? doc : JSON.stringify(doc)}`

test('chat change: a change made at once is shown with what it did and that it cannot be undone', () => {
  const text = entry('addon__tables__rows-insert', { kind: 'applied', tool: 'x', applied: { id: 'o1', addonId: 'tables', action: 'write', count: 2, undoable: false }, note: 'n' })
  assert.deepEqual(addonChange(text), { kind: 'applied', id: 'o1', addonId: 'tables', tool: 'rows-insert', summary: '{"table":"t"}', action: 'write', count: 2, undoable: false, changeId: '', resourceId: '', undo: '', reason: '', connection: '', exitCode: null, files: [] })
})

test('chat change: a change the add-on kept a change set for can be undone, with what undo does', () => {
  const text = entry('addon__tables__rows-insert', { kind: 'applied', applied: { id: 'o1', addonId: 'tables', resourceId: 'r0123456789abcdef0123456789abcde', action: 'write', count: 2, undoable: true, changeId: 't0123abc', undo: 'Delete the 2 rows added to People' } })
  assert.deepEqual(addonChange(text), { kind: 'applied', id: 'o1', addonId: 'tables', tool: 'rows-insert', summary: '{"table":"t"}', action: 'write', count: 2, undoable: true, changeId: 't0123abc', resourceId: 'r0123456789abcdef0123456789abcde', undo: 'Delete the 2 rows added to People', reason: '', connection: '', exitCode: null, files: [] })
})

test('chat change: a change that cannot be undone says why, without repeating the sentence the card already has', () => {
  const text = entry('addon__tables__rows-delete', { kind: 'applied', applied: { id: 'o1', action: 'write', count: 9, undoable: false, reason: 'cannot be undone: the data it changed is too large to keep' } })
  const c = addonChange(text)
  assert.equal(c.undoable, false)
  assert.equal(c.reason, 'the data it changed is too large to keep')
})

test('chat change: an undo button needs a change ID and a resource ID of the right shape, never model text', () => {
  const base = { kind: 'applied', applied: { count: 1, undoable: true, undo: 'x' } }
  const bad = (a) => addonChange(entry('addon__tables__rows-insert', { ...base, applied: { ...base.applied, ...a } }))
  assert.equal(bad({ changeId: '', resourceId: 'r0123456789abcdef0123456789abcde' }).undoable, false, 'no change ID')
  assert.equal(bad({ changeId: 't1', resourceId: '' }).undoable, false, 'no resource')
  assert.equal(bad({ changeId: '../x', resourceId: 'r0123456789abcdef0123456789abcde' }).undoable, false, 'a path in the change ID')
  assert.equal(bad({ changeId: 't1', resourceId: 'a/b' }).undoable, false, 'a path in the resource ID')
  assert.equal(bad({ changeId: 'T1', resourceId: 'r0123456789abcdef0123456789abcde' }).undoable, false)
  const ok = bad({ changeId: 't1', resourceId: 'r0123456789abcdef0123456789abcde' })
  assert.equal(ok.undoable, true)
})

test('chat change: a change the host could not apply is shown as waiting, never as made', () => {
  const text = entry('addon__tables__rows-insert', { kind: 'proposal', proposal: { id: 'p1' } })
  assert.deepEqual(addonChange(text), { kind: 'proposed', id: 'p1', addonId: 'tables', tool: 'rows-insert', summary: '{"table":"t"}', proposalId: 'p1' })
})

test('chat change: a waiting change offers its approval only for an ID of the host proposal shape', () => {
  const waiting = (id) => addonChange(entry('addon__gdrive__update-file', { kind: 'proposal', proposal: { id } }))
  assert.equal(waiting('prop-01HZX.4:a').proposalId, 'prop-01HZX.4:a')
  assert.equal(waiting('../confirm').proposalId, '', 'a path')
  assert.equal(waiting('a b').proposalId, '', 'a space')
  assert.equal(waiting(7).proposalId, '', 'not a string')
  assert.equal(waiting('').proposalId, '')
  // The operation key keeps its old shape, so a confirmed result still replaces the waiting row.
  assert.equal(waiting('../confirm').id, '../confirm')
})

test('chat change: other entries, other tools and capped or invalid output show nothing', () => {
  assert.equal(addonChange(entry('addon__tables__rows-get', { kind: 'result', tool: 'x' })), null)
  assert.equal(addonChange(entry('bash', { kind: 'applied', applied: { undoable: true } })), null, 'a tool outside the add-on namespace')
  assert.equal(addonChange(entry('addon__tables__rows-insert', '{"kind":"applied","applied":{"id":"o')), null, 'capped output')
  assert.equal(addonChange('addon__tables__rows-insert: {}'), null)
  assert.equal(addonChange(undefined), null)
})

test('chat change: only the host decides what is undoable', () => {
  const text = entry('addon__tables__rows-insert', { kind: 'applied', applied: { undoable: 'yes', count: 'many', action: 7 } })
  assert.deepEqual(addonChange(text), { kind: 'applied', id: '', addonId: 'tables', tool: 'rows-insert', summary: '{"table":"t"}', action: '', count: 0, undoable: false, changeId: '', resourceId: '', undo: '', reason: '', connection: '', exitCode: null, files: [] })
})

// A call made through tool_call on a deferred add-on tool is written under the
// add-on tool's own name (the server carries it into the entry), so it reads
// exactly like the typed call.
test('chat change: a deferred add-on tool called through tool_call shows the same note, Undo and refusal as the typed call', () => {
  const applied = { kind: 'applied', applied: { id: 'o1', addonId: 'notes', action: 'write', count: 1, undoable: true, changeId: 't0123abc', resourceId: 'r0123456789abcdef0123456789abcde', undo: 'Delete the note' } }
  const typed = addonChange(entry('addon__notes__add-note', applied))
  assert.equal(typed.undoable, true)
  assert.deepEqual(addonChange(entry('addon__notes__add-note', applied)), typed)
  assert.equal(toolRefusal(entry('addon__notes__add-note', { kind: 'error', code: 'not_permitted' })).addonId, 'notes')
  assert.deepEqual(addonChange(entry('addon__notes__add-note', { kind: 'proposal' })), { kind: 'proposed', id: '', addonId: 'notes', tool: 'add-note', summary: '{"table":"t"}', proposalId: '' })
})

test('chat change: an entry named tool_call never passes for an add-on tool, so model text cannot forge a note', () => {
  const applied = { kind: 'applied', applied: { id: 'o1', addonId: 'notes', action: 'write', count: 1, undoable: true, changeId: 't0123abc', resourceId: 'r0123456789abcdef0123456789abcde' } }
  assert.equal(addonChange(entry('tool_call', applied)), null)
  assert.equal(addonChange(`tool_call: {"name":"addon__notes__add-note"}\n${JSON.stringify(applied)}`), null)
})

test('output card uses only owner-published file references', () => {
  const id = 'ab'.repeat(16)
  const file = { name: 'report.txt', path: `/workspace/output/${id}/report.txt` }
  const show = applied => addonChange(entry('addon__reports__generate', { kind: 'applied', applied })).files
  assert.deepEqual(show({chatOutputs:true, result:{files:[file]}}), [{ id, name: 'report.txt', size: -1, preview: '', previewTruncated: false }])
  assert.deepEqual(show({chatOutputs:true, result:{files:[{...file,path:'https://remote.test/file'}]}}), [])
  assert.deepEqual(show({result:{files:[file]}}), [])
  assert.deepEqual(show({chatOutputs:true,result:{payload:{files:[file]}}}), [])
})

// The card of a turn: one group per add-on, one call per operation, each file
// once. The SSH-like add-on runs commands, keeps no change set and publishes
// the output of a long command as files.
const hex = (n) => n.toString(16).padStart(32, '0')
const out = (n, name, bytes) => ({ name, path: `/workspace/output/${hex(n)}/${name}`, savedBytes: bytes, preview: 'x', previewTruncated: n === 2 })
const run = (op, command, { files = [], exitCode = 0, summary } = {}) => ({
  text: `addon__ssh__run: ${summary ?? JSON.stringify({ host: 'ops@vm.example.test', command })}\n${JSON.stringify({
    kind: 'applied', connection: 'as Devbox, host ops@vm.example.test',
    applied: { chatOutputs: true, id: op, addonId: 'ssh', action: 'write', count: 0, undoable: false, reason: NO_CHANGE_SET, result: { status: { exitCode }, files } },
  })}`,
  duration: 400,
})

test('change groups: the calls of one add-on are one group, with the command, the files and the connection', () => {
  const [g] = groupAddonChanges([
    run('o1', 'uname -a'),
    run('o2', 'df -h', { files: [out(1, 'stdout.txt', 1964)] }),
    run('o3', 'journalctl -u web', { files: [out(2, 'stdout.txt', 48213), out(3, 'stderr.txt', 182)] }),
  ])
  assert.equal(g.addonId, 'ssh')
  assert.equal(g.run, true)
  assert.equal(g.connection, 'Devbox')
  assert.deepEqual(g.calls.map(c => c.arg), ['uname -a', 'df -h', 'journalctl -u web'])
  assert.equal(g.files, 3)
  assert.deepEqual(g.calls[2].files.map(f => [f.name, f.size, f.previewTruncated]), [['stdout.txt', 48213, true], ['stderr.txt', 182, false]])
  assert.equal(g.total, 1200)
  assert.deepEqual([g.undoable, g.notUndoable, g.waiting, g.failed], [0, 3, 0, 0])
  assert.deepEqual(g.reasons, [NO_CHANGE_SET])
})

test('change groups: one operation stored twice is one call, and a file is listed once', () => {
  const groups = groupAddonChanges([
    run('o1', 'ls', { files: [out(1, 'stdout.txt', 10)] }),
    { ...run('o1', 'ls', { files: [out(1, 'stdout.txt', 10)], summary: 'confirmed' }), duration: null },
    run('o2', 'ls -la', { files: [out(1, 'stdout.txt', 10)] }),
  ])
  assert.equal(groups.length, 1)
  const [g] = groups
  assert.deepEqual(g.calls.map(c => c.arg), ['ls', 'ls -la'], 'the confirmed copy keeps the command of the call')
  assert.equal(g.files, 1)
  assert.deepEqual(g.calls[1].files, [])
})

test('change groups: an applied result replaces the waiting proposal of the same operation, never the other way', () => {
  const proposal = { text: `addon__ssh__run: {"command":"reboot"}\n${JSON.stringify({ kind: 'proposal', proposal: { id: 'o9' } })}`, duration: 100 }
  const confirmed = run('o9', '', { summary: 'confirmed' })
  for (const order of [[proposal, confirmed], [confirmed, proposal]]) {
    const [g] = groupAddonChanges(order)
    assert.equal(g.calls.length, 1)
    assert.equal(g.calls[0].change.kind, 'applied')
    assert.equal(g.calls[0].arg, order[0] === proposal ? 'reboot' : '')
    assert.equal(g.waiting, 0)
  }
})

test('change groups: a change that waits is counted as waiting, never as failed', () => {
  const held = { text: `addon__gdrive__update-file: {"file":"Plan.md"}\n${JSON.stringify({ kind: 'proposal', proposal: { id: 'p-1' } })}`, duration: null }
  const [g] = groupAddonChanges([held])
  assert.deepEqual([g.waiting, g.failed, g.calls[0].failed], [1, 0, false])
  // Counter-check: a command that ran and exited non-zero still counts as failed.
  const [r] = groupAddonChanges([run('o1', 'false', { exitCode: 1 })])
  assert.deepEqual([r.failed, r.calls[0].failed], [1, true])
})

test('change groups: add-ons are grouped apart, failed commands and undoable changes are counted', () => {
  const tables = { text: `addon__tables__rows-insert: {"table":"t"}\n${JSON.stringify({ kind: 'applied', applied: { id: 't1', addonId: 'tables', resourceId: 'r0123456789abcdef0123456789abcde', action: 'write', count: 2, undoable: true, changeId: 't0123abc' } })}`, duration: null }
  const refusal = { text: `addon__ssh__run: {}\n${JSON.stringify({ kind: 'error', code: 'not_permitted' })}`, duration: 5 }
  const groups = groupAddonChanges([run('o1', 'false', { exitCode: 1 }), tables, refusal, run('o2', 'true')])
  assert.deepEqual(groups.map(g => g.addonId), ['ssh', 'tables'])
  assert.deepEqual([groups[0].calls.length, groups[0].failed], [2, 1])
  assert.equal(groups[0].calls[0].failed, true)
  assert.deepEqual([groups[1].run, groups[1].undoable, groups[1].notUndoable, groups[1].total], [false, 1, 0, null])
  assert.equal(groups[1].calls[0].arg, '', 'no telling argument: the card names the tool')
})

test('change groups: nothing to group gives no group', () => {
  assert.deepEqual(groupAddonChanges([]), [])
  assert.deepEqual(groupAddonChanges(undefined), [])
  assert.deepEqual(groupAddonChanges([{ text: 'bash: ls\nfile' }]), [])
})

// The entry the chat stores for a held change, written by the server's own test
// (core/application/studio_addons_test.go). The card reads it exactly as stored,
// so the Review and confirm button finds the proposal; a card that parsed a form
// the server never wrote left the button out in every real chat.
test('chat change: a held change in the form the server stores offers its approval', async () => {
  const { readFile } = await import('node:fs/promises')
  const stored = await readFile(new URL('./fixtures/held-change-entry.txt', import.meta.url), 'utf8')
  const c = addonChange(stored)
  assert.equal(c?.kind, 'proposed', 'the stored held change is not read as one')
  assert.equal(c.proposalId, 't2df028cd858e11585979e41c7c04f2fc')
  assert.equal(c.addonId, 'tracker')
  assert.equal(c.tool, 'update-item')
  const [group] = groupAddonChanges([{ text: stored, duration: null }])
  assert.equal(group.waiting, 1, 'the card does not say the change waits')
  assert.equal(group.failed, 0, 'a waiting change counted as failed')
  // Counter-check: the sentence the server stored before gave no card at all.
  assert.equal(addonChange('addon__tracker__update-item: {"id":"0"}\nThe add-on tracker proposed a change (write, proposal p1). Nothing has been changed.'), null)
})

// After the person confirmed a held change in the browser, the host notes the
// applied change in the chat with the same operation ID (a Go test writes both
// fixtures). The card draws the operation once, as applied: no longer waiting
// and without the Review button.
test('chat change: a held change the person confirmed is drawn as applied, not as waiting', async () => {
  const { readFile } = await import('node:fs/promises')
  const held = await readFile(new URL('./fixtures/held-change-entry.txt', import.meta.url), 'utf8')
  const confirmed = await readFile(new URL('./fixtures/held-change-confirmed-entry.txt', import.meta.url), 'utf8')
  const [group] = groupAddonChanges([{ text: held, duration: null }, { text: confirmed, duration: null }])
  assert.equal(group.calls.length, 1, 'the confirmed change was drawn as a second change')
  assert.equal(group.waiting, 0, 'the card still says the change waits')
  assert.equal(group.calls[0].change.kind, 'applied')
  assert.equal(group.calls[0].change.id, 't2df028cd858e11585979e41c7c04f2fc')
  // Counter-check: without the note the same change still waits.
  assert.equal(groupAddonChanges([{ text: held, duration: null }])[0].waiting, 1)
})

test('chat change: a decided proposal is announced to the chat, a pending one is not', async () => {
  const { PROPOSAL_SETTLED, announceProposalSettled } = await import('../../src/utils/proposalSettled.js')
  const seen = []
  const target = new EventTarget()
  target.addEventListener(PROPOSAL_SETTLED, (e) => seen.push(e.detail))
  announceProposalSettled({ id: 'p1', state: 'applied' }, target)
  announceProposalSettled({ id: 'p2', state: 'pending' }, target)
  announceProposalSettled({ id: 'p3', state: 'cancelled' }, target)
  announceProposalSettled(null, target)
  assert.deepEqual(seen, [{ id: 'p1', state: 'applied' }, { id: 'p3', state: 'cancelled' }])
})

// In a real chat the confirmed entry comes at the end, after the answer of the
// turn that left the change waiting: the card of that turn learns it from the
// whole chat (settledChanges), not from its own run.
test('chat change: the card of an earlier turn draws a change confirmed later in the chat as applied', async () => {
  const { readFile } = await import('node:fs/promises')
  const held = await readFile(new URL('./fixtures/held-change-entry.txt', import.meta.url), 'utf8')
  const confirmed = await readFile(new URL('./fixtures/held-change-confirmed-entry.txt', import.meta.url), 'utf8')
  const settled = settledChanges([held, confirmed])
  assert.deepEqual([...settled.keys()], ['t2df028cd858e11585979e41c7c04f2fc'])
  const [group] = groupAddonChanges([{ text: held, duration: null }], settled)
  assert.equal(group.waiting, 0, 'the earlier card still says the change waits')
  assert.equal(group.calls[0].change.kind, 'applied')
  // Counter-checks: a change made at once is no confirmation, and without one
  // the held change still waits.
  assert.equal(settledChanges([held]).size, 0)
  assert.equal(groupAddonChanges([{ text: held, duration: null }], settledChanges([held]))[0].waiting, 1)
})
