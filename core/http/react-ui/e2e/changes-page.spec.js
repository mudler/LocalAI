import { test, expect } from './coverage-fixtures.js'

// Single operations on the Changes page: the Running tab while they run, the
// History tab when they failed or ended. The runs are in updates-run.spec.js.

const RUNNING = '/app/changes?tab=running'
const HISTORY = '/app/changes?tab=history'
const entry = (page, name) => page.getByTestId('change-entry').filter({ hasText: name })

const stub = (page, { operations = [], paused, history = [], retention } = {}) => Promise.all([
  page.route('**/api/operations', (route) => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify({ operations, paused }),
  })),
  page.route('**/api/operations/history', (route) => route.fulfill({
    contentType: 'application/json',
    body: JSON.stringify({ operations: history, retention }),
  })),
  page.route(/\/api\/updates\/runs(\?.*)?$/, (route) => route.fulfill({ json: { runs: [] } })),
])

test('lists live operations and cancels one from a labelled button', async ({ page }) => {
  await stub(page, {
    operations: [{
      id: 'gemma-3-27b-it',
      name: 'gemma-3-27b-it',
      jobID: 'job-gemma',
      progress: 22,
      taskType: 'installation',
      isBackend: false,
      isQueued: false,
      isDeletion: false,
      cancellable: true,
      phase: 'downloading',
    }],
  })

  let cancelledPath = ''
  await page.route('**/api/operations/job-gemma/cancel', (route) => {
    cancelledPath = new URL(route.request().url()).pathname
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })

  await page.goto(RUNNING)

  const card = page.locator('.operation-card').filter({ hasText: 'gemma-3-27b-it' })
  await expect(card).toBeVisible()
  await expect(card).toContainText('22%')

  await card.locator('.operation-card__cancel').click()
  // A cancel waits for its undo window. Nothing has been stopped yet.
  await expect(page.getByTestId('activity-undo-toast')).toContainText('Cancelling gemma-3-27b-it')
  await expect(card).toContainText('Cancelling unless you undo')
  expect(cancelledPath).toBe('')
  await expect.poll(() => cancelledPath, { timeout: 15_000 }).toBe('/api/operations/job-gemma/cancel')
})

const download = (id, over = {}) => ({
  id,
  name: id,
  jobID: `job-${id}`,
  progress: 22,
  taskType: 'installation',
  isBackend: false,
  isQueued: false,
  isDeletion: false,
  cancellable: true,
  pausable: true,
  phase: 'downloading',
  ...over,
})

test('undoing a cancel keeps the download running and never calls the server', async ({ page }) => {
  await stub(page, { operations: [download('gemma-3-27b-it')] })
  const calls = []
  await page.route('**/api/operations/job-gemma-3-27b-it/*', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.goto(RUNNING)

  const card = page.locator('.operation-card').filter({ hasText: 'gemma-3-27b-it' })
  await card.locator('.operation-card__cancel').click()
  await page.getByTestId('activity-undo-toast').getByRole('button', { name: 'Undo' }).click()

  await expect(page.getByTestId('activity-undo-toast')).toHaveCount(0)
  await expect(card.locator('.operation-card__cancel')).toBeVisible()
  await expect(card).not.toContainText('Cancelling unless you undo')
  // The window is 8 seconds; wait it out to be sure nothing was queued.
  await page.waitForTimeout(9_000)
  expect(calls).toEqual([])
})

test('closing the undo toast cancels at once', async ({ page }) => {
  await stub(page, { operations: [download('gemma-3-27b-it')] })
  const calls = []
  await page.route('**/api/operations/job-gemma-3-27b-it/cancel', (route) => {
    calls.push('cancel')
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.goto(RUNNING)
  await page.locator('.operation-card__cancel').click()
  await page.getByTestId('activity-undo-toast').getByRole('button', { name: 'Cancel now' }).click()
  await expect.poll(() => calls).toEqual(['cancel'])
})

test('cancelling a second download ends the first one\'s window', async ({ page }) => {
  await stub(page, { operations: [download('alpha'), download('beta')] })
  const calls = []
  await page.route('**/api/operations/*/cancel', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.goto(RUNNING)
  await page.locator('.operation-card').filter({ hasText: 'alpha' }).locator('.operation-card__cancel').click()
  await page.locator('.operation-card').filter({ hasText: 'beta' }).locator('.operation-card__cancel').click()
  // One toast at a time, and the first cancel went through.
  await expect(page.getByTestId('activity-undo-toast')).toHaveCount(1)
  await expect(page.getByTestId('activity-undo-toast')).toContainText('Cancelling beta')
  await expect.poll(() => calls).toEqual(['/api/operations/job-alpha/cancel'])
})

test('leaving the page runs a cancel that was still waiting', async ({ page }) => {
  await stub(page, { operations: [download('gemma-3-27b-it')] })
  const calls = []
  await page.route('**/api/operations/job-gemma-3-27b-it/cancel', (route) => {
    calls.push('cancel')
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.goto(RUNNING)
  await page.locator('.operation-card__cancel').click()
  await expect(page.getByTestId('activity-undo-toast')).toBeVisible()
  await page.getByRole('link', { name: 'Backends', exact: true }).first().click()
  await expect.poll(() => calls).toEqual(['cancel'])
})

test('a download shows its progress, its size and the time left', async ({ page }) => {
  await stub(page, {
    operations: [download('gemma-3-27b-it', { progress: 38, currentBytes: 1.4 * 1024 ** 3, totalBytes: 3.8 * 1024 ** 3 })],
  })
  await page.goto(RUNNING)
  const card = page.locator('.operation-card').filter({ hasText: 'gemma-3-27b-it' })
  await expect(card.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '38')
  await expect(card).toContainText('1.4 GB / 3.8 GB')
  await expect(card.getByRole('button', { name: 'Pause gemma-3-27b-it and keep downloaded data' })).toBeVisible()
})

test('a cancelled install can be started again from the record', async ({ page }) => {
  await stub(page, {
    history: [{
      id: 'whisper-large-v3', name: 'whisper-large-v3', jobID: 'job-w', isBackend: false, taskType: 'installation',
      outcome: 'cancelled', startedAt: '2026-07-28T13:40:00Z', finishedAt: '2026-07-28T13:41:00Z',
    }, {
      id: 'piper', name: 'piper', jobID: 'job-p', isBackend: true, taskType: 'deletion',
      outcome: 'cancelled', startedAt: '2026-07-28T13:40:00Z', finishedAt: '2026-07-28T13:41:00Z',
    }],
  })
  const calls = []
  await page.route('**/api/models/install/**', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.goto(HISTORY)
  // A cancelled removal is not an install, so it offers nothing to start.
  await expect(page.getByTestId('change-retry')).toHaveCount(1)
  await entry(page, 'whisper-large-v3').getByRole('button', { name: 'Start again: whisper-large-v3' }).click()
  await expect.poll(() => calls).toEqual(['/api/models/install/whisper-large-v3'])
  await expect(page).toHaveURL(/tab=running/)
})

test('shows a GGUF scan warning on a running install and in the record', async ({ page }) => {
  const line = 'GGUF scan: m.gguf is SUSPICIOUS (overlay_unexplained: trailing data). The file was kept.'
  await stub(page, {
    operations: [{ ...download('gemma-3-27b-it'), warnings: [line] }],
    history: [{
      id: 'gemma-3-27b-it', name: 'gemma-3-27b-it', jobID: 'job-g', isBackend: false, taskType: 'installation',
      outcome: 'completed', warnings: [line], startedAt: '2026-07-28T13:40:00Z', finishedAt: '2026-07-28T13:41:00Z',
    }],
  })
  await page.goto(RUNNING)
  await expect(page.getByTestId('operation-warning')).toContainText('SUSPICIOUS')
  await page.goto(HISTORY)
  await expect(page.getByTestId('change-warning')).toContainText('The file was kept')
})

test('nothing running and nothing changed: each tab says so and names the next step', async ({ page }) => {
  await stub(page)
  await page.goto(RUNNING)
  await expect(page.getByTestId('running-empty')).toContainText('Nothing is running')
  await page.goto(HISTORY)
  await expect(page.getByTestId('history-empty')).toContainText('No changes yet')
  await expect(page.getByTestId('history-empty').getByRole('link', { name: 'Browse models' })).toHaveAttribute('href', '/app/models')
  // This server has no change log: what it lists is in its memory.
  await expect(page.getByTestId('history-limits')).toContainText('the last 50 only. They are lost when')
})

test('fits a phone, with the actions under the name', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await stub(page, { operations: [download('gemma-3-27b-it')] })
  await page.goto(RUNNING)
  const card = page.locator('.operation-card').filter({ hasText: 'gemma-3-27b-it' })
  await expect(card.locator('.operation-card__cancel')).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(overflow).toBeLessThanOrEqual(1)
})

test('pauses a model download without invoking destructive cancel', async ({ page }) => {
  await stub(page, { operations: [download('gemma-3-27b-it', { jobID: 'job-gemma' })] })

  const requests = []
  await page.route('**/api/operations/job-gemma/pause', (route) => {
    requests.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.route('**/api/operations/job-gemma/cancel', (route) => {
    requests.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })

  await page.goto(RUNNING)

  const card = page.locator('.operation-card').filter({ hasText: 'gemma-3-27b-it' })
  await card.locator('.operation-card__pause').click()

  await expect.poll(() => requests).toEqual(['/api/operations/job-gemma/pause'])
})

test('offers no Pause for what the server could not go on with', async ({ page }) => {
  await stub(page, { operations: [download('sherpa-onnx', { isBackend: true, pausable: undefined })] })
  await page.goto(RUNNING)
  const card = page.locator('.operation-card').filter({ hasText: 'sherpa-onnx' })
  await expect(card.locator('.operation-card__cancel')).toBeVisible()
  await expect(card.locator('.operation-card__pause')).toHaveCount(0)
})

const PAUSED = { id: 'g@qwen3-14b', name: 'qwen3-14b', jobID: 'job-paused', progress: 40, currentBytes: 4 * 1024 ** 3, totalBytes: 10 * 1024 ** 3, source: 'person', userID: 'u1', startedAt: '2026-07-28T13:40:00Z' }

test('a paused install stays listed and Resume starts it', async ({ page }) => {
  const state = { operations: [], paused: [PAUSED] }
  await stub(page)
  await page.route('**/api/operations', (route) => route.fulfill({ json: state }))
  const calls = []
  await page.route('**/api/operations/job-paused/*', (route) => {
    calls.push(`${route.request().method()} ${new URL(route.request().url()).pathname}`)
    state.operations = [download('qwen3-14b', { id: 'g@qwen3-14b', jobID: 'job-resumed', progress: 41 })]
    delete state.paused
    return route.fulfill({ json: { jobID: 'job-resumed', message: 'Installation resumed' } })
  })
  await page.goto(RUNNING)
  const card = page.locator('.operation-card').filter({ hasText: 'qwen3-14b' })
  await expect(card).toHaveAttribute('data-state', 'paused')
  await expect(card).toContainText('Paused')
  await expect(card).toContainText('40%')
  await expect(card.locator('.operation-card__pause')).toHaveCount(0)
  await expect(card.locator('.operation-card__cancel')).toBeVisible()
  await card.getByRole('button', { name: 'Resume qwen3-14b' }).click()
  await expect.poll(() => calls).toEqual(['POST /api/operations/job-paused/resume'])
  await expect(card).toHaveCount(1)
  await expect(card).toHaveAttribute('data-state', 'running')
})

test('a Resume that the server refuses says why', async ({ page }) => {
  await stub(page, { paused: [PAUSED] })
  await page.route('**/api/operations/job-paused/resume', (route) => route.fulfill({ status: 409, json: { error: { code: 409, message: 'the install is not paused', type: 'resume_failed' } } }))
  await page.goto(RUNNING)
  await page.getByTestId('operation-resume').click()
  await expect(page.getByText('Could not resume: the install is not paused').first()).toBeVisible()
  await expect(page.getByTestId('operation-resume')).toBeEnabled()
})

test('a change says who asked, by which way, and the version', async ({ page }) => {
  await stub(page, {
    retention: { days: 30, keep: 200 },
    history: [
      { id: 'a', name: 'by-assistant', jobID: 'a', isBackend: false, taskType: 'installation', outcome: 'completed', source: 'assistant', userID: 'u1', finishedAt: '2026-07-28T13:44:00Z' },
      { id: 'b', name: 'by-key', jobID: 'b', isBackend: true, taskType: 'installation', outcome: 'completed', source: 'api_key', toVersion: 'v1.2.0', finishedAt: '2026-07-28T13:43:00Z' },
      { id: 'c', name: 'before', jobID: 'c', isBackend: true, taskType: 'upgrade', outcome: 'completed', fromVersion: 'v1', toVersion: 'v2', source: 'auto', finishedAt: '2026-07-28T13:42:00Z' },
      { id: 'd', name: 'of-a-run', jobID: 'd', isBackend: true, taskType: 'upgrade', outcome: 'completed', inRun: true, finishedAt: '2026-07-28T13:41:00Z' },
    ],
  })
  await page.goto(HISTORY)
  await expect(page.getByTestId('change-entry')).toHaveCount(3)
  await expect(entry(page, 'by-assistant').getByTestId('change-who')).toContainText('Assistant')
  await expect(entry(page, 'by-key').getByTestId('change-who')).toHaveText('API key')
  await expect(entry(page, 'by-key').getByTestId('change-versions')).toHaveText('version v1.2.0')
  await expect(entry(page, 'before').getByTestId('change-versions')).toContainText('v2')
  const limits = page.getByTestId('history-limits')
  await expect(limits).toContainText('Changes are kept for 30 days.')
  await expect(limits).toContainText('the newest 200 update runs')
  await expect(limits).not.toContainText('restarts')
  await expect(limits).not.toContainText('does not know')

  await page.getByTestId('history-who-assistant').click()
  await expect(page).toHaveURL(/who=assistant/)
  await expect(page.getByTestId('change-entry')).toHaveCount(1)
  await expect(entry(page, 'by-assistant')).toBeVisible()
})

test('separates an unacknowledged failure from the record', async ({ page }) => {
  await stub(page, {
    operations: [{
      id: 'sherpa-onnx',
      name: 'sherpa-onnx',
      jobID: 'job-sherpa',
      progress: 0,
      taskType: 'installation',
      isBackend: true,
      isQueued: false,
      isDeletion: false,
      cancellable: false,
      error: 'no space left on device',
    }],
    history: [{
      id: 'bark-cpp',
      name: 'bark-cpp',
      jobID: 'job-bark',
      isBackend: true,
      taskType: 'installation',
      outcome: 'failed',
      error: 'checksum mismatch',
      startedAt: '2026-07-28T13:40:00Z',
      finishedAt: '2026-07-28T13:41:00Z',
    }],
  })

  await page.goto(HISTORY)

  // Live and unacknowledged: a card that needs a decision.
  await expect(page.locator('.operation-card--error')).toContainText('sherpa-onnx')
  // Dismissed earlier: an entry of its day.
  await expect(entry(page, 'bark-cpp')).toContainText('checksum mismatch')
})

test('a failure waits in History and is not listed as running', async ({ page }) => {
  // Section membership has to be unambiguous: the same job showing twice makes
  // the two failure paths (retry / dismiss) impossible to reason about.
  await stub(page, {
    operations: [
      {
        id: 'model-a',
        name: 'model-a',
        jobID: 'job-a',
        progress: 40,
        taskType: 'installation',
        isBackend: false,
        isQueued: false,
        isDeletion: false,
        cancellable: true,
      },
      {
        id: 'sherpa-onnx',
        name: 'sherpa-onnx',
        jobID: 'job-sherpa',
        progress: 0,
        taskType: 'installation',
        isBackend: true,
        isQueued: false,
        isDeletion: false,
        cancellable: false,
        error: 'no space left on device',
      },
    ],
  })

  await page.goto(RUNNING)

  await expect(page.locator('.operation-card')).toHaveCount(1)
  await expect(page.locator('.operation-card')).toContainText('model-a')
  await expect(page.getByTestId('changes-tab-history')).toContainText('1')
  await page.getByTestId('changes-tab-history').click()
  await expect(page.getByTestId('history-waiting').locator('.operation-card')).toHaveCount(1)
  await expect(page.getByTestId('history-waiting')).toContainText('sherpa-onnx')
})

test('retrying a failed backend install dismisses it before reinstalling', async ({ page }) => {
  // Order is load-bearing: a bare reinstall overwrites the opcache entry
  // without going through recordTerminal, so the failure would never reach the
  // record.
  await stub(page, {
    operations: [{
      id: 'sherpa-onnx',
      name: 'sherpa-onnx',
      fullName: 'localai@sherpa-onnx',
      jobID: 'job-sherpa',
      progress: 0,
      taskType: 'installation',
      isBackend: true,
      isQueued: false,
      isDeletion: false,
      cancellable: false,
      error: 'no space left on device',
    }],
  })

  const calls = []
  await page.route('**/api/operations/job-sherpa/dismiss', (route) => {
    calls.push('dismiss')
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.route('**/api/backends/install/**', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })

  await page.goto(HISTORY)

  await page.locator('.operation-card__retry').click()

  await expect.poll(() => calls).toEqual(['dismiss', '/api/backends/install/localai@sherpa-onnx'])
})

test('retry dismisses the job it was pressed on, not another sharing its id', async ({ page }) => {
  // /api/operations strips the "node:<id>:" prefix, so a local install and a
  // node-scoped install of one backend arrive with the same id and different
  // jobIDs. Dismissing by id retired whichever came first, which both left the
  // acted-on failure live and silently retired an unrelated one.
  const failed = (over) => ({
    id: 'sherpa-onnx',
    name: 'sherpa-onnx',
    fullName: 'sherpa-onnx',
    progress: 0,
    taskType: 'installation',
    isBackend: true,
    isQueued: false,
    isDeletion: false,
    cancellable: false,
    error: 'no space left on device',
    ...over,
  })
  await stub(page, {
    operations: [
      failed({ jobID: 'job-local' }),
      failed({ jobID: 'job-node', nodeID: 'node-1' }),
    ],
  })

  const calls = []
  await page.route('**/api/operations/*/dismiss', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })
  await page.route('**/api/nodes/*/backends/install', (route) => {
    calls.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })

  await page.goto(HISTORY)

  // Nothing on screen tells the two cards apart, which is the point: they
  // share a name and an id, and only the jobID behind each one differs. The
  // node-scoped job is second in the payload, so it is the second card.
  await expect(page.locator('.operation-card')).toHaveCount(2)
  await page.locator('.operation-card').nth(1).locator('.operation-card__retry').click()

  await expect.poll(() => calls).toEqual([
    '/api/operations/job-node/dismiss',
    '/api/nodes/node-1/backends/install',
  ])
})

test('the dismiss control also acts on the job it belongs to', async ({ page }) => {
  // Same hazard as retry: the card's X passed the display id too.
  const failed = (over) => ({
    id: 'sherpa-onnx',
    name: 'sherpa-onnx',
    fullName: 'sherpa-onnx',
    progress: 0,
    taskType: 'installation',
    isBackend: true,
    isQueued: false,
    isDeletion: false,
    cancellable: false,
    error: 'no space left on device',
    ...over,
  })
  await stub(page, {
    operations: [
      failed({ jobID: 'job-local' }),
      failed({ jobID: 'job-node', nodeID: 'node-1' }),
    ],
  })

  const dismissed = []
  await page.route('**/api/operations/*/dismiss', (route) => {
    dismissed.push(new URL(route.request().url()).pathname)
    return route.fulfill({ contentType: 'application/json', body: '{}' })
  })

  await page.goto(HISTORY)

  await expect(page.locator('.operation-card')).toHaveCount(2)
  await page.locator('.operation-card').nth(1).locator('.operation-card__hide').click()

  await expect.poll(() => dismissed).toEqual(['/api/operations/job-node/dismiss'])
})

test('a filter matching nothing does not claim the instance is empty', async ({ page }) => {
  // Three model records on file: telling the user nothing has ever run, while
  // the header counts those same three, is simply false.
  await stub(page, {
    history: [1, 2, 3].map((n) => ({
      id: `model-${n}`,
      name: `model-${n}`,
      jobID: `job-${n}`,
      isBackend: false,
      taskType: 'installation',
      outcome: 'completed',
      startedAt: '2026-07-28T13:40:00Z',
      finishedAt: '2026-07-28T13:40:20Z',
    })),
  })

  await page.goto(HISTORY)
  await expect(page.getByTestId('change-entry')).toHaveCount(3)

  await page.getByTestId('history-kind-backend').click()

  await expect(page).toHaveURL(/kind=backend/)
  await expect(page.getByTestId('history-none')).toBeVisible()
  await expect(page.getByTestId('history-empty')).toHaveCount(0)
  // And the way back out is on screen.
  await page.getByTestId('history-none').getByRole('button').click()
  await expect(page.getByTestId('change-entry')).toHaveCount(3)
})

test('a cancelled deletion reports the cancellation, not a removal', async ({ page }) => {
  await stub(page, {
    history: [{
      id: 'model-a',
      name: 'model-a',
      jobID: 'job-a',
      isBackend: false,
      taskType: 'deletion',
      outcome: 'cancelled',
      startedAt: '2026-07-28T13:40:00Z',
      finishedAt: '2026-07-28T13:40:02Z',
    }],
  })

  await page.goto(HISTORY)

  await expect(page.getByTestId('change-entry')).toContainText('Removal of model-a cancelled')
  await expect(page.getByTestId('change-entry')).not.toContainText('Removed')
})

test('an implausible or zero duration never reaches the row', async ({ page }) => {
  await stub(page, {
    history: [
      {
        id: 'zero-span',
        name: 'zero-span',
        jobID: 'job-zero',
        isBackend: false,
        taskType: 'installation',
        outcome: 'completed',
        // recordTerminal seeds StartedAt = FinishedAt and only overwrites it
        // with a real stamp, so this is an ordinary arrival.
        startedAt: '2026-07-28T13:40:00Z',
        finishedAt: '2026-07-28T13:40:00Z',
      },
      {
        id: 'zero-stamp',
        name: 'zero-stamp',
        jobID: 'job-stamp',
        isBackend: false,
        taskType: 'installation',
        outcome: 'completed',
        startedAt: '0001-01-01T00:00:00Z',
        finishedAt: '2026-07-28T13:41:00Z',
      },
    ],
  })

  await page.goto(HISTORY)

  const zeroSpan = entry(page, 'zero-span')
  await expect(zeroSpan).toContainText('Installed zero-span')
  await expect(zeroSpan).not.toContainText('took')

  // A zero-value Go stamp is not a duration. The row says what happened and
  // stops, rather than stating a span of millennia as fact.
  const zeroStamp = entry(page, 'zero-stamp')
  await expect(zeroStamp).toContainText('Installed zero-stamp')
  await expect(zeroStamp).not.toContainText('took')
})

test('a failed removal offers no retry, because retry only means install', async ({ page }) => {
  await stub(page, {
    operations: [{
      id: 'model-a',
      name: 'model-a',
      fullName: 'model-a',
      jobID: 'job-a',
      progress: 0,
      taskType: 'deletion',
      isBackend: false,
      isQueued: false,
      isDeletion: true,
      cancellable: false,
      error: 'file is busy',
    }],
  })

  await page.goto(HISTORY)

  await expect(page.locator('.operation-card--error')).toBeVisible()
  await expect(page.locator('.operation-card__retry')).toHaveCount(0)
  // And it must not claim an install was attempted.
  await expect(page.locator('.operation-card--error')).not.toContainText('install')
})

test('filters the record down to backends', async ({ page }) => {
  await stub(page, {
    history: [
      {
        id: 'gemma-3-27b-it',
        name: 'gemma-3-27b-it',
        jobID: 'job-gemma',
        isBackend: false,
        taskType: 'installation',
        outcome: 'completed',
        startedAt: '2026-07-28T13:40:00Z',
        finishedAt: '2026-07-28T13:41:30Z',
      },
      {
        id: 'bark-cpp',
        name: 'bark-cpp',
        jobID: 'job-bark',
        isBackend: true,
        taskType: 'installation',
        outcome: 'completed',
        startedAt: '2026-07-28T13:40:00Z',
        finishedAt: '2026-07-28T13:40:20Z',
      },
    ],
  })

  await page.goto(HISTORY)
  await expect(page.getByTestId('change-entry')).toHaveCount(2)

  await page.getByTestId('history-kind-backend').click()

  await expect(page.getByTestId('change-entry')).toHaveCount(1)
  await expect(page.getByTestId('change-entry')).toContainText('bark-cpp')
})

test('says which file of a model with several files is downloading, without the server path', async ({ page }) => {
  await stub(page, {
    operations: [{
      id: 'my-import',
      name: 'my-import',
      jobID: 'job-import',
      progress: 40,
      taskType: 'installation',
      isBackend: false,
      isQueued: false,
      isDeletion: false,
      cancellable: true,
      message: 'processing file: /models/my-import/b.gguf.partial. Total: 1.0 GiB. Current: 10 MiB',
      fileName: 'b.gguf',
      fileIndex: 2,
      fileCount: 3,
    }],
  })
  await page.goto(RUNNING)

  const card = page.locator('.operation-card').filter({ hasText: 'my-import' })
  await expect(card.getByTestId('operation-file')).toHaveText('File 2 of 3: b.gguf')
  await expect(card).not.toContainText('/models/')
})

test('Only problems leaves the failures, in the address, and a source that cannot be read says what is missing', async ({ page }) => {
  await stub(page, {
    history: [
      { id: 'good', name: 'good', jobID: 'g', isBackend: true, taskType: 'installation', outcome: 'completed', finishedAt: '2026-07-28T13:41:00Z' },
      { id: 'bad', name: 'bad', jobID: 'b', isBackend: true, taskType: 'installation', outcome: 'failed', error: 'checksum mismatch', finishedAt: '2026-07-28T13:42:00Z' },
    ],
  })
  await page.route(/\/api\/updates\/runs(\?.*)?$/, (route) => route.fulfill({ status: 500, json: { error: 'boom' } }))
  await page.goto(HISTORY)
  await expect(page.getByTestId('change-entry')).toHaveCount(2)
  await expect(page.getByTestId('history-partial')).toContainText('Update runs are missing from this list.')
  await page.getByTestId('history-problems').click()
  await expect(page).toHaveURL(/problems=1/)
  await expect(page.getByTestId('change-entry')).toHaveCount(1)
  await expect(entry(page, 'bad')).toBeVisible()
  // These entries say no who: the filter says why nothing is left.
  await page.getByTestId('history-who-person').click()
  await expect(page.getByTestId('history-none')).toBeVisible()
  await expect(page.getByTestId('changes-history')).toContainText('The server does not know who made some of the changes')
})

test('the addresses of the old pages keep the filter, the run and the tab', async ({ page }) => {
  await stub(page)
  for (const [from, to] of [
    ['/app/activity', /\/app\/changes\?tab=running$/],
    ['/app/updates', /\/app\/changes$/],
    ['/app/updates?filter=needs-you', /\/app\/changes\?filter=needs-you$/],
    ['/app/updates?run=r1', /\/app\/changes\?run=r1&tab=history$/],
  ]) {
    await page.goto(from)
    await expect(page).toHaveURL(to)
  }
})
