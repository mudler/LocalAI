// The hooks of the move from Home into a new chat, mounted in a page: what
// Home shows at the press, in each motion mode, and how it comes back.
import test from 'node:test'
import assert from 'node:assert/strict'
import { act, closeAll, mount, React, settle } from './domharness.mjs'
import { jsxServer } from './ssrjsx.mjs'

const h = React.createElement
const server = await jsxServer({
  '../router': 'export const preloadRoute = (path) => { (globalThis.__preloaded ||= []).push(path) }',
})
const { useComposerDeparture, motionMode } = await server.ssrLoadModule('/src/hooks/useComposerTransition.js')
const { useHomeIdle } = await server.ssrLoadModule('/src/hooks/useHomeIdle.js')
const { default: ComposerStage } = await server.ssrLoadModule('/src/components/home/ComposerStage.jsx')
const { peekHandoff, clearHandoff, markArrived } = await server.ssrLoadModule('/src/utils/composerHandoff.js')
test.afterEach(async () => {
  await closeAll()
  delete document.startViewTransition
  delete window.matchMedia
  delete document.documentElement.dataset.handoff
  clearHandoff()
})
test.after(() => server.close())

const html = () => document.documentElement
// jsdom says every page is hidden; the tests say which one is.
let hidden = false
Object.defineProperty(document, 'hidden', { get: () => hidden, configurable: true })
async function setHidden(value) {
  hidden = value
  await act(async () => { document.dispatchEvent(new window.Event('visibilitychange')) })
}
const page = () => document.querySelector('.home-page')

// Home, as far as the hooks look at it.
let api = null
function Home({ idle }) {
  const ref = React.useRef(null)
  api = useComposerDeparture(ref)
  const life = useHomeIdle(ref, idle || {})
  return h('div', { className: 'home-page', 'data-depart': api.depart || undefined },
    h(ComposerStage, { stage: api.stage }),
    h('div', { className: 'home-compose', ref },
      h('form', { className: 'home-cmd' },
        h('textarea', { className: 'home-textarea', placeholder: life.placeholder || 'Message...', readOnly: true }),
        h('button', { type: 'button', className: 'home-send-btn' }))))
}

// A browser with view transitions: the change runs at once and the
// transition ends when the test says so.
function viewTransitions() {
  const made = []
  document.startViewTransition = (update) => {
    let finish
    const finished = new Promise(r => { finish = r })
    const vt = { ready: Promise.resolve(), finished, finish, skipped: false, skipTransition() { vt.skipped = true; finish() } }
    made.push(vt)
    vt.updated = Promise.resolve().then(update)
    return vt
  }
  return made
}
const lessMotion = () => { window.matchMedia = () => ({ matches: true, addEventListener() {}, removeEventListener() {} }) }

test('composer transition: the mode of the page', () => {
  assert.equal(motionMode(), 'sweep')
  viewTransitions()
  assert.equal(motionMode(), 'dock')
  lessMotion()
  assert.equal(motionMode(), 'fade')
  delete document.startViewTransition
  assert.equal(motionMode(), 'none')
})

test('composer transition: without view transitions the message is a bubble on Home at the press', async () => {
  await mount(h(Home))
  assert.equal(document.querySelector('.home-stage'), null)
  let claimed
  await act(async () => { claimed = api.begin({ text: 'Plan three days in Lisbon' }) })
  assert.equal(claimed, true)
  assert.equal(page().dataset.depart, 'stage')
  assert.equal(html().dataset.handoff, 'sweep')
  const stage = document.querySelector('.home-stage')
  assert.equal(stage.getAttribute('aria-hidden'), 'true')
  assert.equal(stage.querySelector('.home-stage__bubble').textContent, 'Plan three days in Lisbon')
  assert.deepEqual(globalThis.__preloaded.slice(-1), ['/app/chats'])
  // A second Enter while it goes claims nothing.
  assert.equal(api.begin({ text: 'again' }), false)
})

test('composer transition: the chat opens after the stage, with where its parts stood', async () => {
  await mount(h(Home))
  await act(async () => { api.begin({ text: 'hi' }) })
  let opened = 0
  await act(async () => { await api.handOff({ chat: { id: 'c1' }, text: 'hi', files: [], started: true }, () => { opened++ }) })
  assert.equal(opened, 1)
  const handoff = peekHandoff('c1')
  assert.equal(handoff.mode, 'sweep')
  assert.equal(handoff.started, true)
  assert.ok(handoff.from.composer && handoff.from.text)
  // The chat page ends the mark once it has slid what differs.
  assert.equal(html().dataset.handoff, 'sweep')
})

test('composer transition: a send that fails brings Home back with nothing left over', async () => {
  await mount(h(Home))
  await act(async () => { api.begin({ text: 'This will not go' }) })
  await act(async () => { api.fail() })
  assert.equal(page().dataset.depart, 'back')
  assert.equal(document.querySelector('.home-stage'), null)
  assert.equal(html().dataset.handoff, undefined)
  assert.equal(document.activeElement, document.querySelector('textarea'))
  assert.equal(document.querySelector('form.home-cmd').style.getPropertyValue('--stage-x'), '')
  await act(async () => { await new Promise(r => setTimeout(r, 250)) })
  assert.equal(page().dataset.depart, undefined)
  // It can be sent again.
  await act(async () => { assert.equal(api.begin({ text: 'This will not go' }), true) })
})

test('composer transition: with view transitions the stage is drawn inside one, and the chat lands in a second', async () => {
  const made = viewTransitions()
  await mount(h(Home))
  await act(async () => {
    api.begin({ text: 'hi' })
    // Nothing is touched in the task of the press: the request goes first.
    assert.equal(html().dataset.handoff, undefined)
    assert.equal(made.length, 0)
    await Promise.resolve()
    // Home is as it was when the browser takes its picture.
    assert.equal(page().dataset.depart, undefined)
    assert.equal(html().dataset.handoff, 'dock')
    await made[0].updated
  })
  assert.equal(made.length, 1)
  assert.equal(page().dataset.depart, 'stage')
  assert.equal(document.querySelector('.home-stage__bubble').textContent, 'hi')

  // The chat does not open while the composer is on its way.
  let opened = 0
  let handed
  await act(async () => { handed = api.handOff({ chat: { id: 'c2' }, text: 'hi', files: [] }, () => { opened++ }) })
  await settle()
  assert.equal(opened, 0)
  assert.equal(made.length, 1)
  await act(async () => { made[0].finish(); await handed })
  assert.equal(made.length, 2)
  assert.equal(html().dataset.handoff, 'land')
  await act(async () => { await Promise.resolve() })
  assert.equal(opened, 1)
  assert.equal(peekHandoff('c2').mode, 'dock')
  // The chat page says it is drawn; the mark goes when the landing ends.
  markArrived('c2')
  await act(async () => { made[1].finish(); await made[1].finished; await new Promise(r => setTimeout(r, 0)) })
  assert.equal(html().dataset.handoff, undefined)
})

test('composer transition: a failure while the composer is on its way skips the transition', async () => {
  const made = viewTransitions()
  await mount(h(Home))
  await act(async () => { api.begin({ text: 'hi' }); await Promise.resolve(); await made[0].updated })
  await act(async () => { api.fail() })
  assert.equal(made[0].skipped, true)
  assert.equal(html().dataset.handoff, undefined)
  assert.equal(document.querySelector('.home-stage'), null)
})

test('composer transition: less motion keeps Home as it is until the chat opens', async () => {
  const made = viewTransitions()
  lessMotion()
  await mount(h(Home))
  await act(async () => { api.begin({ text: 'hi' }) })
  assert.equal(made.length, 0)
  assert.equal(page().dataset.depart, 'out')
  assert.equal(document.querySelector('.home-stage'), null)
  assert.equal(html().dataset.handoff, undefined)
  let opened = 0
  await act(async () => { await api.handOff({ chat: { id: 'c3' }, text: 'hi', files: [] }, () => { opened++ }) })
  assert.equal(made.length, 1)
  assert.equal(html().dataset.handoff, 'fade')
  await act(async () => { await made[0].updated.catch(() => {}); await Promise.resolve() })
  assert.equal(opened, 1)
  assert.equal(peekHandoff('c3').mode, 'fade')
  markArrived('c3')
})

test('composer transition: a send without a message (Live) only fades Home', async () => {
  viewTransitions()
  await mount(h(Home))
  await act(async () => { api.begin() })
  assert.equal(page().dataset.depart, 'out')
  assert.equal(document.querySelector('.home-stage'), null)
  assert.equal(html().dataset.handoff, undefined)
})

test('home idle: the page is marked idle, stands still for a message that leaves, and is unmarked under less motion', async () => {
  const close = await mount(h(Home, { idle: { base: 'Message...', examples: ['Summarize this'] } }))
  assert.equal(page().dataset.idle, 'on')
  await act(async () => { api.begin({ text: 'hi' }) })
  assert.equal(page().dataset.depart, 'stage')
  await close()

  await mount(h(Home, { idle: { base: 'Message...', examples: ['Summarize this'], hasText: true } }))
  assert.equal(page().dataset.idle, 'paused')
  await closeAll()

  lessMotion()
  await mount(h(Home, { idle: { base: 'Message...', examples: ['Summarize this'] } }))
  assert.equal(page().dataset.idle, undefined)
})

test('home idle: a hidden page stands still and goes on when it is seen again', async () => {
  await mount(h(Home, { idle: { base: 'Message...', examples: ['Summarize this'] } }))
  assert.equal(page().dataset.idle, 'on')
  try {
    await setHidden(true)
    assert.equal(page().dataset.idle, 'paused')
  } finally {
    await setHidden(false)
  }
  assert.equal(page().dataset.idle, 'on')
})

test('home idle: the hint goes through the prompts, and stops when the text changes', async (t) => {
  let setText
  function Idle() {
    const ref = React.useRef(null)
    const [text, set] = React.useState('')
    setText = set
    const life = useHomeIdle(ref, { base: 'Message...', examples: ['Summarize this', 'Explain that'], text, hasText: false })
    return h('div', { className: 'home-page' }, h('div', { className: 'home-compose', ref }, h('textarea', { placeholder: life.placeholder, readOnly: true })))
  }
  // The clock is the test's from before the hook starts its timers, so the
  // page is mounted here and not by the harness, which waits on a real one.
  const { createRoot } = await import('react-dom/client')
  t.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] })
  const el = document.body.appendChild(document.createElement('div'))
  const root = createRoot(el)
  const box = () => document.querySelector('textarea')
  const compose = () => document.querySelector('.home-compose')
  try {
    await act(async () => root.render(h(Idle)))
    assert.equal(box().placeholder, 'Message...')
    const pass = (ms) => act(async () => { t.mock.timers.tick(ms) })
    // The old hint fades out, then the next one is there.
    await pass(4000)
    assert.equal(compose().dataset.hint, 'out')
    assert.equal(box().placeholder, 'Message...')
    await pass(200)
    assert.equal(compose().dataset.hint, undefined)
    assert.equal(box().placeholder, 'Summarize this')
    await pass(3800)
    await pass(200)
    assert.equal(box().placeholder, 'Explain that')
    await pass(3800)
    await pass(200)
    assert.equal(box().placeholder, 'Message...')
    // A change of the text: nothing moves until a while after the last one.
    await act(async () => { setText('a') })
    assert.equal(document.querySelector('.home-page').dataset.idle, 'paused')
    await act(async () => { setText('') })
    await pass(5000)
    assert.equal(box().placeholder, 'Message...')
    assert.equal(document.querySelector('.home-page').dataset.idle, 'paused')
    await pass(1000)
    assert.equal(document.querySelector('.home-page').dataset.idle, 'on')
    await pass(4000)
    await pass(200)
    assert.equal(box().placeholder, 'Summarize this')
  } finally {
    await act(async () => root.unmount())
    el.remove()
    t.mock.timers.reset()
  }
})
