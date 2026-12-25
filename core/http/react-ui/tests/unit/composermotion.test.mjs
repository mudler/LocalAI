import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { motionMode, stagesOnPress } from '../../src/utils/motion.js'
import {
  CHAT_LAYOUT, stageTarget, dockRecord, parseDockRecord, riseDistance, dockAndRise, offset, SEND_RING, SEND_ARROW,
} from '../../src/utils/composerMotion.js'

const src = join(dirname(fileURLToPath(import.meta.url)), '../../src')
const css = readFileSync(join(src, 'components/home/motion.css'), 'utf8')

// A 1440 x 900 window with the sidebar open, as Home has it.
const desktop = {
  viewport: { width: 1440, height: 900 },
  main: { left: 240, right: 1440 },
  sidebar: { width: 240, collapsed: 64, folds: true },
  column: 760,
}

test('composer motion: the mode follows the motion setting and the View Transitions API', () => {
  assert.equal(motionMode({ reduced: false, api: true }), 'dock')
  assert.equal(motionMode({ reduced: false, api: false }), 'sweep')
  assert.equal(motionMode({ reduced: true, api: true }), 'fade')
  assert.equal(motionMode({ reduced: true, api: false }), 'none')
})

test('composer motion: without a browser the mode is the one for no API', () => {
  // node has no document and no matchMedia: nothing throws.
  assert.equal(motionMode(), 'sweep')
})

test('composer motion: only the modes with motion show the message at the press', () => {
  assert.deepEqual(['dock', 'sweep', 'fade', 'none'].map(stagesOnPress), [true, true, false, false])
})

test('composer motion: the stage is where the chat page puts its dock and first bubble', () => {
  // The chat folds the sidebar, so the column is centred in the wider room.
  assert.deepEqual(stageTarget(desktop), { left: 372, width: 760, bottom: 866, top: 64 })
  // Focus mode is off: the sidebar stays and the column sits further right.
  assert.deepEqual(stageTarget({ ...desktop, sidebar: { ...desktop.sidebar, folds: false } }), { left: 460, width: 760, bottom: 866, top: 64 })
  // A sidebar that is folded already does not fold again.
  assert.deepEqual(stageTarget({ ...desktop, main: { left: 64, right: 1440 } }), { left: 372, width: 760, bottom: 866, top: 64 })
})

test('composer motion: a narrow window gives the column the room there is', () => {
  const t = stageTarget({ viewport: { width: 800, height: 700 }, main: { left: 0, right: 800 }, sidebar: { width: 240, collapsed: 64, folds: true } })
  assert.deepEqual(t, { left: 24, width: 752, bottom: 666, top: 64 })
  // A phone has the chat page's smaller paddings.
  const phone = stageTarget({ viewport: { width: 390, height: 800 }, main: { left: 0, right: 390 }, sidebar: { width: 240, collapsed: 64, folds: true } })
  assert.equal(phone.left, 12)
  assert.equal(phone.width, 366)
  assert.equal(phone.bottom, 800 - 8 - CHAT_LAYOUT.foot)
  // No room at all never gives a negative width.
  assert.equal(stageTarget({ viewport: { width: 30, height: 100 }, main: { left: 0, right: 30 } }).width, 6)
  assert.equal(stageTarget({ viewport: { width: 10, height: 100 }, main: { left: 0, right: 10 } }).width, 0)
})

test('composer motion: what the last chat measured wins at the same window size only', () => {
  const record = dockRecord({
    viewport: desktop.viewport,
    mainLeft: 64,
    composer: { left: 370, top: 690, width: 764, height: 180 },
    bubble: { left: 900, top: 70, width: 230, height: 47 },
  })
  assert.deepEqual(record, { vw: 1440, vh: 900, mainLeft: 64, left: 370, width: 764, bottom: 870, top: 70 })
  assert.deepEqual(stageTarget({ ...desktop, remembered: record }), { left: 370, width: 764, bottom: 870, top: 70 })
  // Another window size, or a sidebar that will not fold: the estimate again.
  assert.equal(stageTarget({ ...desktop, viewport: { width: 1440, height: 800 }, remembered: record }).bottom, 766)
  assert.equal(stageTarget({ ...desktop, sidebar: { ...desktop.sidebar, folds: false }, remembered: record }).left, 460)
})

test('composer motion: a dock record survives storage and a broken one is dropped', () => {
  const record = { vw: 1440, vh: 900, mainLeft: 64, left: 372, width: 760, bottom: 866, top: 64 }
  assert.deepEqual(parseDockRecord(JSON.stringify(record)), record)
  assert.equal(parseDockRecord(null), null)
  assert.equal(parseDockRecord('{'), null)
  assert.equal(parseDockRecord(JSON.stringify({ ...record, top: 'high' })), null)
  assert.equal(parseDockRecord(JSON.stringify({ vw: 1440 })), null)
  // A composer that was not drawn leaves no record; a chat without a bubble
  // keeps the estimate for it.
  assert.equal(dockRecord({ viewport: desktop.viewport, mainLeft: 64, composer: null }), null)
  assert.equal(dockRecord({ viewport: desktop.viewport, mainLeft: 64, composer: { left: 0, top: 0, width: 0, height: 0 } }), null)
  assert.equal(dockRecord({ viewport: desktop.viewport, mainLeft: 64, composer: { left: 372, top: 695, width: 760, height: 171 }, bubble: null }).top, 64)
})

test('composer motion: the bubble starts just inside the composer it leaves', () => {
  // Home's composer at 200, the bubble at 64..111: 125 px to rise.
  assert.equal(riseDistance(200, { top: 64, height: 47 }), 125)
  // A composer above the bubble's place does not send it downwards.
  assert.equal(riseDistance(20, { top: 64, height: 47 }), 0)
  assert.equal(riseDistance(200, null), 0)
})

test('composer motion: dock and rise animates the parts the style sheet names', () => {
  const moves = dockAndRise({ rise: 125, settle: 420, back: 200, swap: 90, out: 'ease-out', strong: 'ease' })
  const names = moves.map(m => m.pseudo)
  assert.deepEqual(names, [
    '::view-transition-old(handoff-home)',
    '::view-transition-new(handoff-home)',
    '::view-transition-old(handoff-composer)',
    '::view-transition-new(handoff-composer)',
    '::view-transition-new(handoff-text)',
  ])
  for (const m of moves) {
    const part = m.pseudo.match(/\((.+)\)/)[1]
    assert.match(css, new RegExp(`view-transition-name: ${part};`), `${part} has a name in motion.css`)
    // The browser's own cross-fade of that picture is off, so the two never fight.
    assert.ok(css.includes(`html[data-handoff='dock']${m.pseudo}`), `${m.pseudo} is taken over in motion.css`)
    assert.equal(m.options.fill, 'both')
    assert.ok(m.options.duration <= 420)
    for (const frame of m.frames) {
      for (const key of Object.keys(frame)) assert.ok(['opacity', 'transform', 'filter', 'offset'].includes(key), `${key} is not animated`)
    }
  }
  const byName = Object.fromEntries(moves.map(m => [m.pseudo, m]))
  // Home falls back and blurs; it is gone when it ends.
  assert.equal(byName['::view-transition-old(handoff-home)'].frames.at(-1).opacity, 0)
  assert.match(byName['::view-transition-old(handoff-home)'].frames.at(-1).filter, /blur/)
  assert.equal(byName['::view-transition-old(handoff-home)'].options.duration, 200)
  // The card that travels is the new one after a fifth of the way.
  assert.equal(byName['::view-transition-old(handoff-composer)'].options.duration, 90)
  assert.deepEqual(byName['::view-transition-new(handoff-composer)'].frames[1], { opacity: 1, offset: 0.2 })
  // The bubble rises by the distance given and ends in its place.
  const text = byName['::view-transition-new(handoff-text)']
  assert.equal(text.frames[0].transform, 'translateY(125px) scale(.9)')
  assert.equal(text.frames[0].opacity, 0)
  assert.deepEqual(text.frames.at(-1), { transform: 'none', opacity: 1 })
  assert.equal(text.options.duration, 420)
  assert.equal(text.options.easing, 'ease')
})

test('composer motion: Send moves transform and opacity only and ends at rest', () => {
  for (const frames of [SEND_RING, SEND_ARROW]) {
    for (const frame of frames) {
      for (const key of Object.keys(frame)) assert.ok(['opacity', 'transform', 'offset'].includes(key))
    }
  }
  assert.equal(SEND_RING.at(-1).opacity, 0)
  assert.deepEqual(SEND_ARROW.at(-1), { transform: 'none', opacity: 1 })
})

test('composer motion: a part within a pixel of its place is not slid', () => {
  const at = { left: 372, top: 695 }
  assert.equal(offset(at, { left: 372.4, top: 694.6 }), null)
  assert.deepEqual(offset({ left: 380, top: 700 }, at), { dx: 8, dy: 5 })
  assert.equal(offset(null, at), null)
  assert.equal(offset(at, null), null)
})

test('composer motion: the style sheet adds no keyframes and uses the kit\'s', () => {
  assert.equal((css.match(/@keyframes\s/g) || []).length, 0)
  const kit = readFileSync(join(src, '../packages/ui-kit/css/kit.css'), 'utf8')
  const used = new Set([...css.matchAll(/animation:\s*([a-zA-Z-]+)\s/g)].map(m => m[1]).filter(n => n !== 'none'))
  assert.deepEqual([...used].sort(), ['homeRise', 'ui-appear', 'ui-sweep'])
  for (const name of used) assert.match(kit, new RegExp(`@keyframes ${name}\\b`))
})

test('composer motion: every rule that moves at rest is for people who did not ask for less motion', () => {
  // Outside the no-preference blocks only the view transition parts animate,
  // and those are started by a mode that reduced motion never picks.
  let depth = 0
  let guarded = 0
  const loose = []
  for (const line of css.split('\n')) {
    if (/@media \(prefers-reduced-motion: no-preference\)/.test(line)) guarded = depth + 1
    const moves = /^\s*(animation|transition):/.test(line) && !/:\s*none/.test(line)
    if (moves && !(guarded && depth >= guarded)) loose.push(line.trim())
    depth += (line.match(/\{/g) || []).length - (line.match(/\}/g) || []).length
    if (guarded && depth < guarded) guarded = 0
  }
  assert.deepEqual(loose.filter(l => !/ui-appear var\(--dur-(fast|instant|base)\)/.test(l)), [])
})
