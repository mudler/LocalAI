import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import i18next from 'i18next'

import { historyNote, isWait, loopSummary, spanText, trayNote, trayView, untilText, waitView, wakeOf, wakeView } from '../../src/utils/chatLoops.js'

// The real English strings, so a missing key or a changed sentence fails here.
const en = JSON.parse(readFileSync(new URL('../../public/locales/en/chats.json', import.meta.url), 'utf8'))
const i18n = i18next.createInstance()
await i18n.init({ lng: 'en', resources: { en: { chats: en } }, ns: ['chats'], defaultNS: 'chats', interpolation: { escapeValue: false } })
const t = i18n.getFixedT('en', 'chats')

const NOW = Date.parse('2026-11-06T10:00:00Z')
const at = (s) => new Date(NOW + s * 1000).toISOString()

const wait = (watch = {}, extra = {}) => ({
  id: 'w1', prompt: 'Wait for the download', interval: '1m', interval_seconds: 60, state: 'active', runs: 0, running: false,
  kind: 'wait', created: at(-600),
  watch: {
    phase: 'waiting', reason: 'The download of the model files has to finish first.', source_kind: 'tool', source: 'list_downloads',
    mode: 'change', condition: 'the output changes', checks: 4, last_check: at(-20), outcome: 'unchanged',
    next_check: at(40), deadline: at(3540), errors: 0, max_errors: 3, ...watch,
  },
  ...extra,
})

const text = (v, key) => v.facts.find(f => f.key === key)?.text

test('a wait that waits says what for, the source, the condition, the checks, the next check and the deadline', () => {
  const v = waitView(t, wait(), NOW)
  assert.equal(v.phase, 'waiting')
  assert.equal(v.tone, 'run')
  assert.equal(v.title, 'The download of the model files has to finish first.')
  assert.equal(v.meta, 'Checked 4 times · next check in 40 s')
  assert.equal(v.state, '', 'a plain wait has nothing to announce')
  assert.equal(text(v, 'source'), 'Watching tool list_downloads · every 1 min')
  assert.equal(text(v, 'until'), 'Until the output changes')
  assert.equal(text(v, 'checked'), 'Checked 4 times, last 20 s ago · no change')
  assert.match(text(v, 'deadline'), /^Gives up at .+ \(in 59 min\)$/)
  assert.equal(text(v, 'error'), undefined)
})

test('a URL source is shown by the name the server sent, and a first check is counted in the singular', () => {
  const v = waitView(t, wait({ source_kind: 'url', source: 'status.example.com/api/job', checks: 1 }), NOW)
  assert.equal(text(v, 'source'), 'Watching status.example.com/api/job · every 1 min')
  assert.match(text(v, 'checked'), /^Checked 1 time, last 20 s ago/)
})

test('a script source is shown as a script, with the label the server sent and no command', () => {
  const v = waitView(t, wait({ source_kind: 'script', source: 'a script', mode: 'exit_zero', condition: 'the script exits with status 0', checks: 2 }), NOW)
  assert.equal(text(v, 'source'), 'Watching a script · every 1 min')
  assert.equal(text(v, 'until'), 'Until the command succeeds')
})

test('a wait on a sub-agent names the sub-agent, not a job', () => {
  const v = waitView(t, wait({ source_kind: 'agent', source: 'agent-9ab2', mode: 'stall', condition: 'the sub-agent makes no progress for 1m', checks: 1 }), NOW)
  assert.equal(text(v, 'source'), 'Watching sub-agent agent-9ab2 · every 1 min')
})

test('a wait that was not checked yet says so, and does not invent a check', () => {
  const v = waitView(t, wait({ checks: 0, last_check: undefined, outcome: '' }), NOW)
  assert.equal(text(v, 'checked'), 'Not checked yet')
  assert.equal(v.meta, 'Not checked yet · next check in 40 s')
})

test('the first check of a wait for a change is a first reading, never "no change"', () => {
  const v = waitView(t, wait({ checks: 1 }), NOW)
  assert.equal(text(v, 'checked'), 'Checked 1 time, last 20 s ago · baseline recorded')
  assert.match(text(waitView(t, wait({ checks: 1, outcome: 'baseline' }), NOW), 'checked'), /baseline recorded$/)
  assert.match(text(waitView(t, wait({ checks: 1, mode: 'match', pattern: 'ok' }), NOW), 'checked'), /no change$/)
})

test('the name of a tool stays in the details, also when the model gave no reason', () => {
  const v = waitView(t, wait({ reason: '' }), NOW)
  assert.equal(v.title, 'Waiting for a change')
  assert.ok(!`${v.title} ${v.meta}`.includes('list_downloads'))
  assert.equal(waitView(t, wait({ reason: '', source_kind: 'job', source: 'job-ab "build"' }), NOW).title, 'Waiting for a background job')
})

test('the condition is worded here, from the mode and its arguments', () => {
  const u = (w) => untilText(t, wait(w).watch)
  assert.equal(u({}), 'Until the output changes')
  assert.equal(u({ mode: 'match', pattern: 'done|ok' }), 'Until the output matches done|ok')
  assert.equal(u({ mode: 'json_equals', field: 'status', equals: 'ready' }), 'Until status is ready')
  assert.equal(u({ mode: 'exit', source_kind: 'job' }), 'Until the job ends')
  assert.equal(u({ mode: 'stall', source_kind: 'job', idle_seconds: 600 }), 'Until the job writes nothing for 10 min')
  assert.equal(u({ mode: 'exit', source_kind: 'agent' }), 'Until the sub-agent finishes')
  assert.equal(u({ mode: 'stall', source_kind: 'agent', idle_seconds: 60 }), 'Until the sub-agent makes no progress for 1 min')
  const all = { mode: 'all', field: 'status', values: ['completed', 'seeding'] }
  assert.equal(u(all), 'Until all items have status: completed / seeding')
  assert.equal(u({ ...all, selected: true }), 'Until all selected items have status: completed / seeding')
  // An older server sends no arguments, a newer one a mode this page does not know.
  assert.equal(u({ mode: 'match', condition: 'the output matches "x"' }), 'Until the output matches "x"')
  assert.equal(u({ mode: 'later', condition: 'something new' }), 'Until something new')
})

test('the counts of the server show as progress', () => {
  const v = waitView(t, wait({ matched: 1, total: 3, outcome: 'not_yet' }), NOW)
  assert.deepEqual(v.progress, { done: 1, total: 3 })
  assert.equal(v.meta, '1 of 3 done · next check in 40 s')
  assert.match(text(v, 'checked'), /· 1 of 3 done$/)
  assert.equal(waitView(t, wait({ matched: 0, total: 0 }), NOW).progress, null)
})

test('a wait armed again after a failure stays marked until the source works', () => {
  const again = (end, watch) => waitView(t, wait({ earlier: [{ at: at(-600), checks: 3, end }], earlier_checks: 3, ...watch }), NOW)
  assert.equal(again('source_failing', { checks: 0, outcome: '' }).tone, 'error')
  assert.match(again('source_failing', { checks: 0, outcome: '' }).meta, /^source failed · waiting again since .+$/)
  assert.equal(again('source_failing', { checks: 1 }).tone, 'run')
  assert.equal(again('condition_not_met', { checks: 2, matched: 1, total: 3 }).tone, 'error')
  assert.match(again('condition_not_met', { matched: 1, total: 3 }).meta, /^condition not met · waiting again since .+ · 1 of 3 done$/)
  assert.equal(again('condition_met', { checks: 0 }).tone, 'run')
  assert.equal(again('timed_out', { checks: 0 }).tone, 'run')
})

test('failed checks in a row turn the wait amber and show the message and the count of the maximum', () => {
  const v = waitView(t, wait({ errors: 2, outcome: 'error', last_error: 'connection refused' }), NOW)
  assert.equal(v.tone, 'warn')
  assert.equal(text(v, 'error'), 'Last check failed (2 of 3 in a row): connection refused')
  assert.match(text(v, 'checked'), /· failed$/)
  const bare = waitView(t, wait({ errors: 1, outcome: 'error' }), NOW)
  assert.equal(text(bare, 'error'), 'Last check failed (1 of 3 in a row)')
})

test('a wait that is settled and about to wake the model says how it was settled', () => {
  const met = waitView(t, wait({ phase: 'waking', end: 'condition_met', next_check: undefined, outcome: 'changed' }), NOW)
  assert.equal(met.state, 'The condition was met. Asking the model what to do.')
  assert.equal(met.tone, 'ok')
  assert.equal(text(met, 'deadline'), undefined)
  assert.equal(met.title, 'The download of the model files has to finish first.')
  const failing = waitView(t, wait({ phase: 'waking', end: 'source_failing', errors: 3, outcome: 'error', last_error: 'timeout' }), NOW)
  assert.equal(failing.state, 'The source failed. Asking the model what to do.')
  assert.equal(failing.tone, 'error')
  const late = waitView(t, wait({ phase: 'waking', end: 'timed_out' }), NOW)
  assert.equal(late.state, 'Timed out, the condition was not met. Asking the model what to do.')
  assert.equal(late.tone, 'warn')
})

test('a paused wait says it is paused and keeps its reason; it shows no next check', () => {
  const v = waitView(t, wait({ phase: 'paused', next_check: undefined }), NOW)
  assert.equal(v.meta, 'Wait paused')
  assert.equal(v.tone, 'warn')
  assert.equal(v.title, 'The download of the model files has to finish first.')
})

test('a wait that ended because the condition was met reads as done', () => {
  const v = waitView(t, wait({ phase: 'ended', end: 'condition_met', next_check: undefined, outcome: 'changed', checks: 6 }, { state: 'ended' }), NOW)
  assert.equal(v.state, 'Done: the condition was met')
  assert.equal(v.tone, 'ok')
  assert.equal(v.icon, 'check-circle')
  assert.equal(text(v, 'deadline'), undefined)
  assert.match(text(v, 'checked'), /^Checked 6 times/)
})

test('a wait whose source failed ends in red, with the count and the last error, never as success', () => {
  const v = waitView(t, wait({ phase: 'ended', end: 'source_failing', errors: 3, outcome: 'error', last_error: 'status.example.com/api: 503', next_check: undefined }, { state: 'ended' }), NOW)
  assert.equal(v.state, 'Stopped: the source failed 3 times in a row')
  assert.equal(v.tone, 'error')
  assert.equal(v.icon, 'close-circle')
  assert.equal(text(v, 'error'), 'Last error: status.example.com/api: 503')
})

test('a wait that timed out says the condition was not met', () => {
  const v = waitView(t, wait({ phase: 'ended', end: 'timed_out', next_check: undefined }, { state: 'ended' }), NOW)
  assert.equal(v.state, 'Timed out, the condition was not met')
  assert.equal(v.tone, 'warn')
  assert.equal(v.icon, 'warning')
  assert.notEqual(v.state, waitView(t, wait({ phase: 'ended', end: 'condition_met' }, { state: 'ended' }), NOW).state)
})

test('a wait that ended some other way is only stopped', () => {
  const v = waitView(t, wait({ phase: 'ended', end: 'stopped', next_check: undefined }, { state: 'ended' }), NOW)
  assert.equal(v.state, 'Wait stopped')
  assert.equal(v.tone, 'idle')
})

test('the three ways to end differ in tone and in icon, so colour is never the only sign', () => {
  const ends = ['condition_met', 'source_failing', 'timed_out', 'stopped'].map(end => waitView(t, wait({ phase: 'ended', end, errors: 3 }, { state: 'ended' }), NOW))
  assert.equal(new Set(ends.map(v => v.icon)).size, 4)
  assert.equal(new Set(ends.map(v => v.state)).size, 4)
})

test('spans read as seconds, minutes, or hours and minutes', () => {
  assert.equal(spanText(t, 45_000), '45 s')
  assert.equal(spanText(t, 12 * 60_000), '12 min')
  assert.equal(spanText(t, 80 * 60_000), '1 h 20 min')
  assert.equal(spanText(t, 2 * 3600_000), '2 h')
  assert.equal(spanText(t, -5), '0 s')
})

test('a check that just happened says so, and a next check that is due says now', () => {
  const v = waitView(t, wait({ last_check: at(-2), next_check: at(0) }), NOW)
  assert.match(text(v, 'checked'), /last just now/)
  assert.match(v.meta, /next check now$/)
})

test('only a wait with a watch is a wait; a plain loop and nothing at all are not', () => {
  assert.equal(isWait(wait()), true)
  assert.equal(isWait({ id: 'l1', state: 'active', kind: 'wait' }), false)
  assert.equal(isWait({ id: 'l1', state: 'active' }), false)
  assert.equal(isWait(null), false)
})

test('a looping sub-agent shows its loop or its wait in one line', () => {
  const sub = { id: 's1', running: true, loop: { id: 'l9', state: 'active', interval_seconds: 0, runs: 3 } }
  assert.equal(loopSummary(t, sub.loop, NOW), 'self-paced · run 3')
  const w = wait()
  assert.equal(loopSummary(t, w, NOW), 'waiting · Next check in 40 s')
  assert.equal(loopSummary(t, w, NOW, false), 'Next check in 40 s')
  const done = wait({ phase: 'ended', end: 'timed_out' }, { state: 'ended' })
  assert.equal(loopSummary(t, done, NOW), 'ended · timed out')
})

test('every locale has every key of the wait strings', () => {
  const flat = (o, p = '') => Object.entries(o).flatMap(([k, v]) => (v && typeof v === 'object' ? flat(v, `${p}${k}.`) : [`${p}${k}`]))
  const want = [...flat(en.loops.wait), ...flat(en.loops.tray)].sort()
  for (const lng of ['bn', 'de', 'es', 'fr', 'id', 'it', 'ko', 'pt-BR', 'tr', 'zh-CN']) {
    const other = JSON.parse(readFileSync(new URL(`../../public/locales/${lng}/chats.json`, import.meta.url), 'utf8'))
    assert.deepEqual([...flat(other.loops.wait), ...flat(other.loops.tray)].sort(), want, lng)
    assert.ok(other.subAgents.waiting && other.subAgents.looping, lng)
  }
})

// --- The tray ----------------------------------------------------------------

const over = (id, end, last = -60, extra = {}) => wait({ phase: 'ended', end, next_check: undefined, last_check: at(last), ...extra }, { id, state: 'ended' })
const plain = (extra = {}) => ({ id: 'l1', prompt: 'Check the build', state: 'active', interval_seconds: 600, runs: 4, failures: 0, next: at(100), created: at(-6000), ...extra })
const job = (extra = {}) => ({ id: 'j1', label: 'backup', state: 'running', exit: 0, started: at(-720), last_output: at(-3), ...extra })
const keys = (v) => v.rows.map(r => r.key)

test('the tray has one row for each wait, loop and job that goes on', () => {
  const v = trayView(t, [plain(), wait()], [job()], NOW)
  assert.deepEqual(keys(v), ['l1', 'w1', 'j1'])
  assert.deepEqual(v.rows.map(r => r.view.meta.split(' · ')[0]), ['every 10 min', 'Checked 4 times', 'running 12 min'])
  assert.equal(v.history.length, 0)
  assert.equal(trayNote(t, v, true, NOW), '3 tasks')
  assert.equal(trayNote(t, v, false, NOW), '3 tasks · next in 40 s')
})

test('a wait that was armed again keeps one row; its rounds are history', () => {
  const earlier = [{ at: at(-900), checks: 2, end: 'condition_met' }, { at: at(-300), checks: 4, end: 'timed_out' }]
  const v = trayView(t, [wait({ earlier, earlier_checks: 6 })], [], NOW)
  assert.deepEqual(keys(v), ['w1'])
  assert.equal(historyNote(t, v), '6 earlier checks')
  assert.deepEqual(v.history.map(h => h.text), ['Checked 4 times · timed out', 'Checked 2 times · condition met'], 'newest first')
  assert.ok(v.history.every(h => h.item === null), 'a round cannot be cleared apart from its wait')
})

test('a failure comes first and counts as something to look at', () => {
  const v = trayView(t, [plain(), over('bad', 'source_failing', -60, { errors: 3 }), wait()], [job({ id: 'j2', state: 'exited', end: 'exit', exit: 2, ended: at(-5) })], NOW)
  assert.deepEqual(keys(v), ['bad', 'j2', 'l1', 'w1'])
  assert.equal(v.attention, 2)
  assert.equal(trayNote(t, v, true, NOW), '2 tasks · 2 to look at')
  const paused = trayView(t, [plain({ id: 'ok' }), plain({ state: 'paused', failures: 3, reason: 'Paused after 3 failed runs in a row.' })], [], NOW)
  assert.deepEqual(keys(paused), ['l1', 'ok'])
})

test('a failed job that the person put away goes to the history', () => {
  const bad = job({ id: 'j2', state: 'exited', end: 'exit', exit: 2, ended: at(-5) })
  const v = trayView(t, [], [bad], NOW, new Set(['j2']))
  assert.equal(v.rows.length, 0)
  assert.equal(historyNote(t, v), '1 finished')
})

test('what ended well folds while something goes on; when nothing does, the last one keeps a row', () => {
  const done = [over('a', 'condition_met', -900), over('b', 'condition_met', -60)]
  const busy = trayView(t, [...done, wait()], [], NOW)
  assert.deepEqual(keys(busy), ['w1'])
  assert.deepEqual(busy.history.map(h => h.key), ['b', 'a'])
  const quiet = trayView(t, done, [], NOW)
  assert.deepEqual(keys(quiet), ['b'])
  assert.equal(quiet.live, 0)
  assert.equal(historyNote(t, quiet), '1 finished')
  assert.equal(quiet.history[0].item.id, 'a')
})

test('finished jobs alone are one quiet line', () => {
  const v = trayView(t, [], [job({ state: 'exited', end: 'exit', ended: at(-5) })], NOW)
  assert.equal(v.rows.length, 0)
  assert.equal(v.history.length, 1)
})

test('a loop that waits for a yes is something to look at, and is no row of its own', () => {
  const v = trayView(t, [plain({ state: 'pending' })], [], NOW)
  assert.deepEqual([v.pending.length, v.rows.length, v.attention, v.live], [1, 0, 1, 1])
})

test('Stop all waits takes the waits that go on, not the loops', () => {
  const v = trayView(t, [plain(), wait(), wait({ phase: 'paused' }, { id: 'w2', state: 'paused' }), over('x', 'timed_out')], [], NOW)
  assert.deepEqual(v.waits.map(w => w.id).sort(), ['w1', 'w2'])
  assert.deepEqual(trayView(t, undefined, undefined, NOW).rows, [])
})

// --- The wake-up in the transcript ---------------------------------------------

test('a wake-up says how the wait ended, from the mark of the server', () => {
  const w = wakeOf({ text: '[Wait ended: ...', loop: { id: 'w1', run: 1, wait: { end: 'condition_met', checks: 2, reason: 'The download' } } })
  assert.deepEqual(w, { end: 'condition_met', checks: 2, reason: 'The download' })
  const v = wakeView(t, w, at(0))
  assert.equal(v.text, 'condition met · The download')
  assert.equal(v.tone, 'ok')
})

test('a wake-up stored before the mark existed is read from its first line', () => {
  const end = (text) => wakeOf({ text, loop: { id: 'w1', run: 1 } })?.end
  assert.deepEqual(wakeOf({ text: '[Wait ended: the condition was met (changed), after 2 checks.]\nNOT', loop: { id: 'w1', run: 1 } }), { end: 'condition_met', checks: 2, reason: '' })
  assert.equal(end('[Wait ended: the source failed. The condition was NOT met, and you do not know whether it holds.]'), 'source_failing')
  assert.equal(end('[Wait ended: it ran out. The condition was NOT met.]'), 'timed_out')
  assert.equal(end('[Wait ended: job job-1 exited with status 0 after 3m.]'), 'condition_met')
  assert.equal(end('[Wait ended: job job-1 is gone. The condition was NOT met and is not known.]'), 'source_failing')
  assert.equal(end('Check the build'), undefined, 'the run of a loop keeps its label')
  assert.equal(wakeOf({ text: '[Wait ended: it ran out.]' }), null, 'a person can type anything')
})

test('a wait for a whole list shows how many items match', () => {
  const v = waitView(t, wait({ mode: 'all', condition: 'every item has status "completed"', outcome: 'not_yet', matched: 1, total: 3 }), NOW)
  assert.equal(text(v, 'checked'), 'Checked 4 times, last 20 s ago · 1 of 3 done')
})

test('a wait that ended early says that the condition was not met, never that it was', () => {
  const ended = waitView(t, wait({ phase: 'ended', end: 'condition_not_met', next_check: undefined }, { state: 'ended' }), NOW)
  assert.equal(ended.state, 'Ended: the condition was not met')
  assert.equal(ended.tone, 'error')
  const waking = waitView(t, wait({ phase: 'waking', end: 'condition_not_met', next_check: undefined }), NOW)
  assert.equal(waking.state, 'The condition was not met. Asking the model what to do.')
  assert.equal(waking.tone, 'error')
})

test('every time in the tray and the wake line follows the language of the page', () => {
  const hours = (lang) => {
    const v = trayView(t, [
      wait({ earlier: [{ at: at(-600), checks: 1, end: 'source_failing' }], checks: 0, outcome: '' }), plain(),
      over('x', 'timed_out'),
    ], [], NOW, new Set(), lang)
    return [...v.rows.map(r => r.view.meta), v.rows.find(r => r.key === 'w1').view.facts.find(f => f.key === 'deadline').text,
      wakeView(t, { end: 'condition_met', reason: '' }, at(0), lang).time]
  }
  for (const s of hours('en-US')) assert.match(s, /\d\d:\d\d\u00a0[AP]M/)
  for (const s of hours('it')) {
    assert.match(s, /\d\d:\d\d/)
    assert.doesNotMatch(s, /[AP]M/)
  }
})
