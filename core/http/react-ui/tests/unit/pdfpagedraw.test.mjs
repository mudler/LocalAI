import test from 'node:test'
import assert from 'node:assert/strict'
import { MAX_CANVAS, drawPage, openProblem } from '../../src/addons/pdfPageDraw.js'

const tick = () => new Promise(resolve => setImmediate(resolve))

// A document of one page whose render ends when the test says so.
function setup({ width = 600, height = 800, clientWidth = 300 } = {}) {
  const log = []
  let finish, fail
  const promise = new Promise((resolve, reject) => { finish = resolve; fail = reject })
  const page = {
    getViewport: ({ scale }) => ({ width: width * scale, height: height * scale }),
    render: () => { log.push('render'); return { promise, cancel: () => log.push('cancel') } },
    getTextContent: async () => ({ items: [{ str: 'two' }, { str: 'words' }] }),
    cleanup: () => log.push('cleanup'),
  }
  const holder = { style: {}, clientWidth, appendChild: () => log.push('append') }
  const canvas = { width: 0, height: 0, remove: () => log.push('remove') }
  const texts = []
  const errors = []
  const release = () => drawPage({ pdf: { getPage: async () => page }, number: 1, holder, canvas, onText: t => texts.push(t), onError: () => errors.push(1) })
  return { log, finish, fail, canvas, texts, errors, start: release }
}

test('pdfpagedraw: a drawn page is let go with its canvas and what pdf.js decoded', async () => {
  const s = setup()
  const release = s.start()
  await tick()
  assert.equal(s.canvas.width, 600)
  s.finish()
  await tick()
  assert.deepEqual(s.texts, ['two words'])
  assert.deepEqual(s.log, ['render', 'append'])
  release()
  await tick()
  assert.deepEqual(s.log, ['render', 'append', 'cancel', 'remove', 'cleanup'])
  assert.equal(s.canvas.width, 0)
})

test('pdfpagedraw: the page is cleaned up only after a cancelled render settled', async () => {
  const s = setup()
  const release = s.start()
  await tick()
  release()
  await tick()
  assert.deepEqual(s.log, ['render', 'cancel', 'remove'])
  s.fail(new Error('cancelled'))
  await tick()
  assert.deepEqual(s.log, ['render', 'cancel', 'remove', 'cleanup'])
  assert.deepEqual(s.errors, [])
})

test('pdfpagedraw: a page released before it arrived is not rendered', async () => {
  const s = setup()
  s.start()()
  await tick()
  assert.deepEqual(s.log, ['remove', 'cleanup'])
})

test('pdfpagedraw: a failed render is reported', async () => {
  const s = setup()
  s.start()
  await tick()
  s.fail(new Error('bad stream'))
  await tick()
  assert.deepEqual(s.errors, [1])
})

test('pdfpagedraw: the canvas of one page is bounded', async () => {
  const s = setup({ clientWidth: 100000 })
  s.start()
  await tick()
  assert.ok(s.canvas.width * s.canvas.height <= MAX_CANVAS)
})

test('pdfpagedraw: only a bad file is final, a load failure can be retried', () => {
  for (const name of ['InvalidPDFException', 'PasswordException']) assert.equal(openProblem({ name }), 'broken', name)
  for (const error of [new Error('Setting up fake worker failed'), { name: 'UnknownErrorException' }, undefined]) assert.equal(openProblem(error), 'failed')
})
