import test from 'node:test'
import assert from 'node:assert/strict'
import { POLL_INTERVAL_MS, POLL_TIMEOUT_MS, RELOAD_TIMEOUT_MS, createLoadedModelStore } from '../../src/utils/loadedModelStore.js'

const tick = () => new Promise(resolve => setImmediate(resolve))
const model = (v) => [{ id: 'm', engine_defaults: { v } }]

// A store on a hand-driven clock: `step` runs the waiting timer.
function setup(first = []) {
  const server = { list: first, reads: 0 }
  let time = 0
  let waiting = null
  const store = createLoadedModelStore({
    read: async () => { server.reads++; return { loaded_models: server.list } },
    setTimer: (fn) => { waiting = fn; return 1 },
    clearTimer: () => { waiting = null },
    now: () => time,
  })
  const step = async () => {
    const fn = waiting
    waiting = null
    time += POLL_INTERVAL_MS
    fn?.()
    await tick()
  }
  return { server, store, step, idle: () => waiting === null }
}

test('loaded model store: readers share one request and nothing polls when idle', async () => {
  const { server, store, idle } = setup(model(1))
  store.subscribe(() => {})
  store.subscribe(() => {})
  await tick()
  assert.equal(server.reads, 1)
  assert.deepEqual(store.snapshot(), model(1))
  assert.equal(idle(), true)
})

test('loaded model store: after a save it polls until the report differs, then stops', async () => {
  const { server, store, step, idle } = setup(model(1))
  store.subscribe(() => {})
  await tick()
  store.watch('m')
  await tick()
  assert.equal(idle(), false)
  await step()
  server.list = model(2)
  await step()
  assert.deepEqual(store.snapshot(), model(2))
  assert.equal(idle(), true)
})

test('loaded model store: an unload keeps it polling until the model appears again', async () => {
  const { server, store, step, idle } = setup(model(1))
  store.subscribe(() => {})
  await tick()
  server.list = []
  store.watch('m')
  await tick()
  assert.equal(idle(), false)
  server.list = model(1)
  await step()
  assert.equal(idle(), true)
})

test('loaded model store: a reload longer than the timeout is still followed', async () => {
  // A loaded model goes away while it reloads and comes back after 90 s.
  const { server, store, step, idle } = setup(model(1))
  store.subscribe(() => {})
  await tick()
  store.watch('m')
  await tick()
  server.list = []
  for (let i = 0; i < 90000 / POLL_INTERVAL_MS; i++) await step()
  assert.equal(idle(), false)
  server.list = model(2)
  await step()
  assert.deepEqual(store.snapshot(), model(2))
  assert.equal(idle(), true)
})

test('loaded model store: a reload that never ends stops at the reload timeout', async () => {
  const { server, store, step, idle } = setup(model(1))
  store.subscribe(() => {})
  await tick()
  store.watch('m')
  await tick()
  server.list = []
  for (let i = 0; i <= RELOAD_TIMEOUT_MS / POLL_INTERVAL_MS + 1; i++) await step()
  assert.equal(idle(), true)
})

test('loaded model store: the poll gives up after the timeout', async () => {
  const { server, store, step, idle } = setup([])
  store.subscribe(() => {})
  await tick()
  store.watch('m')
  await tick()
  for (let i = 0; i <= POLL_TIMEOUT_MS / POLL_INTERVAL_MS; i++) await step()
  assert.equal(idle(), true)
  assert.ok(server.reads <= POLL_TIMEOUT_MS / POLL_INTERVAL_MS + 3)
})

test('loaded model store: no readers, no timer; a new reader resumes the poll', async () => {
  const { store, idle } = setup([])
  const leave = store.subscribe(() => {})
  await tick()
  store.watch('m')
  await tick()
  leave()
  assert.equal(idle(), true)
  store.subscribe(() => {})
  await tick()
  assert.equal(idle(), false)
})
