import { test, expect } from './coverage-fixtures.js'

// Roll back from the History tab: the button is where the server says it can
// go back, the dialog says what happens, and the kept versions can be deleted.

const HISTORY = '/app/changes?tab=history'
const at = (minutes) => new Date(Date.now() - minutes * 60_000).toISOString()
const update = (name, jobID, over = {}) => ({
  jobID, id: name, name, isBackend: true, taskType: 'upgrade', outcome: 'completed', startedAt: at(6), finishedAt: at(5),
  fromVersion: '1.0', toVersion: '2.0', source: 'person', ...over,
})
const kept = (name, change, over = {}) => ({
  kind: 'backend', name, current: '2.0', version: '1.0', replaced_at: at(5), change_id: change, size: 1024 * 1024 * 50, available: true, ...over,
})

async function stub(page, { history = [], items = [], keep = true, status = 200 } = {}) {
  const calls = []
  const state = { items, keep }
  await page.route('**/api/operations', route => route.fulfill({ json: { operations: [] } }))
  await page.route('**/api/operations/history', route => route.fulfill({ json: { operations: history } }))
  await page.route(/\/api\/updates\/runs(\?.*)?$/, route => route.fulfill({ json: { runs: [] } }))
  await page.route(/\/api\/previous-versions(\/.*)?$/, (route) => {
    const req = route.request()
    const path = decodeURIComponent(new URL(req.url()).pathname)
    if (req.method() === 'GET') {
      return route.fulfill({ status, json: { keep: state.keep, total_size: state.items.reduce((n, i) => n + i.size, 0), items: state.items } })
    }
    calls.push(`${req.method()} ${path}`)
    if (req.method() === 'DELETE') { state.items = []; return route.fulfill({ json: { deleted: 1 } }) }
    return route.fulfill({ json: { jobID: 'r1', kind: 'backend', name: 'llama-cpp' } })
  })
  return { calls, state }
}
const entry = (page, name) => page.getByTestId('change-entry').filter({ hasText: name })

test('only the change the server can undo offers a roll back, after a dialog', async ({ page }) => {
  const { calls } = await stub(page, {
    history: [update('llama-cpp', 'j1'), update('whisper', 'j2')],
    items: [
      kept('llama-cpp', 'j1', { nodes: [{ node_id: '1', node_name: 'node-a', state: 'ready' }, { node_id: '2', node_name: 'node-b', state: 'older_worker' }] }),
      kept('whisper', 'j2', { available: false, reason: 'no_node' }),
    ],
  })
  await page.goto(HISTORY)
  await expect(entry(page, 'whisper')).toBeVisible()
  await expect(entry(page, 'whisper').getByTestId('change-rollback')).toHaveCount(0)
  await entry(page, 'llama-cpp').getByTestId('change-rollback').click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog).toContainText('llama-cpp goes from 2.0 to 1.0.')
  await expect(dialog.getByTestId('rollback-nodes')).toContainText('node-b: the worker is older')
  expect(calls).toEqual([])
  await dialog.getByRole('button', { name: 'Roll back' }).click()
  await expect.poll(() => calls).toEqual(['POST /api/previous-versions/backend/llama-cpp/rollback'])
  await expect(dialog).toHaveCount(0)
  await expect(page.getByTestId('changes-page')).toHaveAttribute('data-tab', 'history')
})

test('a model says what must be downloaded and which edits are lost', async ({ page }) => {
  await stub(page, {
    history: [update('tiny', 'j3', { isBackend: false })],
    items: [kept('tiny', 'j3', { kind: 'model', download: true, download_size: 3 * 1024 * 1024, config_edited: true })],
  })
  await page.goto(HISTORY)
  await entry(page, 'tiny').getByTestId('change-rollback').click()
  const dialog = page.getByRole('alertdialog')
  await expect(dialog.getByTestId('rollback-download')).toContainText('3')
  await expect(dialog.getByTestId('rollback-edited')).toBeVisible()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toHaveCount(0)
})

test('a roll back offers its undo', async ({ page }) => {
  await stub(page, { history: [update('llama-cpp', 'r1', { taskType: 'rollback' })], items: [kept('llama-cpp', 'r1', { newer: true, current: '1.0', version: '2.0' })] })
  await page.goto(HISTORY)
  await expect(entry(page, 'llama-cpp')).toContainText('Rolled back llama-cpp')
  await expect(entry(page, 'llama-cpp').getByTestId('change-rollback')).toHaveText('Undo roll back')
})

test('the kept versions show their disk space, can be deleted and turned off', async ({ page }) => {
  const { calls, state } = await stub(page, { items: [kept('llama-cpp', 'j1')] })
  const saved = []
  await page.route('**/api/settings', (route) => {
    if (route.request().method() !== 'POST') return route.fulfill({ json: {} })
    saved.push(route.request().postDataJSON())
    state.keep = false
    return route.fulfill({ json: { success: true } })
  })
  await page.goto(HISTORY)
  await expect(page.getByTestId('kept-total')).toContainText('50')
  await page.getByTestId('kept-switch').click()
  await expect.poll(() => saved).toEqual([{ keep_previous_versions: false }])
  await page.getByTestId('kept-toggle').click()
  await page.getByTestId('kept-delete').click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
  await expect.poll(() => calls).toEqual(['DELETE /api/previous-versions/backend/llama-cpp'])
  await expect(page.getByTestId('kept-total')).toContainText('None')
})

test('nothing is offered when the kept versions cannot be read', async ({ page }) => {
  await stub(page, { history: [update('llama-cpp', 'j1')], items: [kept('llama-cpp', 'j1')], status: 500 })
  await page.goto(HISTORY)
  await expect(page.getByTestId('kept-error')).toBeVisible()
  await expect(page.getByTestId('change-rollback')).toHaveCount(0)
})
