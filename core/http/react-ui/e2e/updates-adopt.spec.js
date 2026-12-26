import { test, expect } from './coverage-fixtures.js'
import { mockLedger } from './ledger-fixtures.js'
import { mockOperate } from './operate-fixtures.js'
import { minutesAgo, mockUpdates, modelItem, modelSnapshotOf, snapshotOf } from './updates-fixtures.js'

// Adopt: a model installed before LocalAI recorded where it came from shows as
// unknown (legacy-sidecar). The Changes page and the Models inspector offer
// Adopt; one gallery adopts at once, several open an inline picker, and every
// adoption is followed by a model check. "Adopt all" adopts every such model
// and sums up; a failed adoption keeps a retry and the picker; a model can be
// dismissed (kept on the server) and restored. The API is stubbed.

const rowOf = (page, name) => page.locator(`[data-testid="update-row"][data-name="${name}"]`)
const toast = (page, text) => (text ? page.getByTestId('model-adopt-toast').filter({ hasText: text }) : page.getByTestId('model-adopt-toast'))
const dialog = (page) => page.getByTestId('model-adopt-picker')
const legacy = (name, extra = {}) => modelItem(name, 'unknown', { reason: 'legacy-sidecar', gallery: '', entryName: '', availableDigest: '', installedDigest: '', ...extra })

// After the adoption the next check knows the model.
const adopted = (name) => () => modelSnapshotOf([modelItem(name, 'up-to-date')])

async function setup(page, items, over = {}) {
  await mockOperate(page)
  return mockUpdates(page, { snapshot: snapshotOf([]), models: modelSnapshotOf(items), ...over })
}

test.describe('Changes page: adopt', () => {
  test('one gallery adopts at once, then the model is checked and the row moves', async ({ page }) => {
    const state = await setup(page, [legacy('qwen3-4b')], { onModelCheck: adopted('qwen3-4b') })
    await page.goto('/app/changes')
    const row = rowOf(page, 'qwen3-4b')
    await expect(row).toHaveAttribute('data-state', 'unknown')
    await expect(page.locator('[data-section="model"]')).toContainText('qwen3-4b')
    await expect(row).toContainText('LocalAI did not record where this model came from. Adopt it to get updates. Your config is not changed.')
    await row.getByRole('button', { name: 'Adopt qwen3-4b' }).click()
    await expect(toast(page)).toContainText('qwen3-4b adopted from gallery localai')
    expect(state.modelCalls.filter(c => c.action === 'adopt')).toEqual([{ action: 'adopt', name: 'qwen3-4b', body: {} }])
    expect(state.modelChecks).toBe(1)
    await expect(rowOf(page, 'qwen3-4b')).toHaveCount(0)
    await expect(page.locator('[data-group="current"]')).toContainText('qwen3-4b')
  })

  test('the menu has the same action, and the button shows it is working', async ({ page }) => {
    const state = await setup(page, [legacy('qwen3-4b')], { onModelCheck: adopted('qwen3-4b') })
    await page.route(/\/api\/models\/[^/]+\/adopt$/, async (route) => {
      await new Promise(resolve => setTimeout(resolve, 700))
      return route.fulfill({ json: { name: 'qwen3-4b', gallery: 'localai', entry: 'qwen3-4b', filesMatch: true } })
    })
    await page.goto('/app/changes')
    const row = rowOf(page, 'qwen3-4b')
    await row.getByRole('button', { name: 'More actions for qwen3-4b' }).click()
    await expect(page.getByRole('menuitem', { name: 'Adopt' })).toBeVisible()
    await page.keyboard.press('Escape')
    const button = row.getByTestId('model-adopt')
    await button.click()
    await expect(button).toBeDisabled()
    await expect(toast(page)).toContainText('adopted')
    expect(state.modelChecks).toBe(1)
  })

  test('more than one gallery opens the inline picker; the pick is sent and the model checked', async ({ page }) => {
    const state = await setup(page, [legacy('qwen3-4b')], {
      onModelCheck: adopted('qwen3-4b'),
      modelReply: (action, _name, body) => (action === 'adopt' && !body.gallery
        ? { status: 409, json: { error: 'more than one gallery lists an entry for this model; name the gallery: localai@qwen3-4b, community@qwen3-4b-instruct', candidates: ['localai@qwen3-4b', 'community@qwen3-4b-instruct'] } }
        : null),
    })
    await page.goto('/app/changes')
    await rowOf(page, 'qwen3-4b').getByTestId('model-adopt').click()
    await expect(dialog(page)).toBeVisible()
    await expect(dialog(page).getByTestId('model-adopt-option')).toHaveCount(2)
    await expect(dialog(page)).toContainText('community')
    const confirm = dialog(page).getByTestId('model-adopt-confirm')
    await expect(confirm).toBeDisabled()
    expect(state.modelChecks).toBe(0)
    await expect(dialog(page).getByTestId('model-adopt-gallery')).toHaveValue('')
    await dialog(page).getByRole('radio').nth(1).check()
    await confirm.click()
    await expect(dialog(page)).toHaveCount(0)
    const calls = state.modelCalls.filter(c => c.action === 'adopt')
    expect(calls.map(c => c.body)).toEqual([{}, { gallery: 'community', entry: 'qwen3-4b-instruct' }])
    expect(state.modelChecks).toBe(1)
    await expect(toast(page)).toContainText('adopted from gallery community')
  })

  test('a refusal in the picker stays in the picker', async ({ page }) => {
    await setup(page, [legacy('qwen3-4b')], {
      modelReply: (action, _name, body) => {
        if (action !== 'adopt') return null
        if (!body.gallery) return { status: 409, json: { error: 'name the gallery', candidates: ['localai@qwen3-4b', 'community@qwen3-4b'] } }
        return { status: 422, json: { error: 'the gallery and entry named do not list this model' } }
      },
    })
    await page.goto('/app/changes')
    await rowOf(page, 'qwen3-4b').getByTestId('model-adopt').click()
    await dialog(page).getByRole('radio').first().check()
    await dialog(page).getByTestId('model-adopt-confirm').click()
    await expect(page.getByTestId('model-adopt-error')).toContainText('Could not adopt: the gallery and entry named do not list this model')
    await expect(dialog(page)).toBeVisible()
  })

  test('no gallery lists the model: the picker names a gallery and searches its entries', async ({ page }) => {
    const state = await setup(page, [legacy('my-finetune')], {
      onModelCheck: adopted('my-finetune'),
      entries: [
        { name: 'base-7b', gallery: 'localai', description: '' },
        { name: 'base-7b-instruct', gallery: 'localai', description: '' },
        { name: 'base-7b', gallery: 'community', description: '' },
      ],
      modelReply: (action, _name, body) => (action === 'adopt' && !body.entry
        ? { status: 422, json: { error: 'no configured gallery lists an entry for this model; name the gallery and the entry', code: 'adopt_needs_input', candidates: [] } }
        : null),
    })
    await page.goto('/app/changes')
    const row = rowOf(page, 'my-finetune')
    await row.getByTestId('model-adopt').click()
    await expect(dialog(page)).toBeVisible()
    await expect(row.getByTestId('model-adopt-failure')).toContainText('Needs your choice')
    const confirm = dialog(page).getByTestId('model-adopt-confirm')
    await expect(confirm).toBeDisabled()
    await expect(dialog(page).getByTestId('model-adopt-gallery').locator('option')).toHaveText(['Any gallery', 'localai', 'community'])
    await dialog(page).getByTestId('model-adopt-gallery').selectOption('localai')
    await expect(dialog(page).getByTestId('model-adopt-option')).toHaveCount(2)
    await dialog(page).getByTestId('model-adopt-search').fill('instruct')
    await expect(dialog(page).getByTestId('model-adopt-option')).toHaveCount(1)
    expect(state.listCalls).toContain('instruct')
    await dialog(page).getByRole('radio').check()
    await confirm.click()
    await expect(dialog(page)).toHaveCount(0)
    expect(state.modelCalls.filter(c => c.action === 'adopt').map(c => c.body)).toEqual([{}, { gallery: 'localai', entry: 'base-7b-instruct' }])
    expect(state.modelChecks).toBe(1)
    await expect(toast(page)).toContainText('my-finetune adopted from gallery localai')
  })

  test('gallery@entry typed by hand is sent as the explicit body', async ({ page }) => {
    const state = await setup(page, [legacy('my-finetune')], {
      onModelCheck: adopted('my-finetune'),
      modelReply: (action, _name, body) => (action === 'adopt' && !body.entry
        ? { status: 422, json: { error: 'no configured gallery lists an entry for this model; name the gallery and the entry', code: 'adopt_needs_input' } }
        : null),
    })
    await page.goto('/app/changes')
    await rowOf(page, 'my-finetune').getByTestId('model-adopt').click()
    const confirm = dialog(page).getByTestId('model-adopt-confirm')
    await expect(confirm).toBeDisabled()
    await dialog(page).getByTestId('model-adopt-free').fill('community@base-7b')
    await expect(confirm).toBeEnabled()
    await confirm.click()
    await expect(dialog(page)).toHaveCount(0)
    expect(state.modelCalls.filter(c => c.action === 'adopt').map(c => c.body)).toEqual([{}, { gallery: 'community', entry: 'base-7b' }])
  })

  test('a failed adoption keeps Retry adopt and the picker, and the retry works', async ({ page }) => {
    let attempts = 0
    const state = await setup(page, [legacy('qwen3-4b')], {
      onModelCheck: adopted('qwen3-4b'),
      modelReply: (action) => {
        if (action !== 'adopt') return null
        attempts += 1
        return attempts === 1 ? { status: 409, json: { error: 'the model is busy: an upgrade runs' } } : null
      },
    })
    await page.goto('/app/changes')
    const row = rowOf(page, 'qwen3-4b')
    await row.getByTestId('model-adopt').click()
    await expect(toast(page)).toContainText('qwen3-4b could not be adopted: the model is busy')
    await expect(row.getByTestId('model-adopt-failure')).toContainText('the model is busy')
    await expect(row.getByTestId('model-adopt')).toHaveText('Retry adopt')
    await row.getByRole('button', { name: 'More actions for qwen3-4b' }).click()
    await expect(page.getByRole('menuitem', { name: 'Choose gallery and entry' })).toBeVisible()
    await page.keyboard.press('Escape')
    await row.getByTestId('model-adopt').click()
    await expect(toast(page, 'adopted from gallery localai')).toBeVisible()
    expect(state.modelCalls.filter(c => c.action === 'adopt')).toHaveLength(2)
    await expect(rowOf(page, 'qwen3-4b')).toHaveCount(0)
  })

  test('the menu opens the picker for a model that was never refused', async ({ page }) => {
    await setup(page, [legacy('qwen3-4b')])
    await page.goto('/app/changes')
    const row = rowOf(page, 'qwen3-4b')
    await row.getByRole('button', { name: 'More actions for qwen3-4b' }).click()
    await page.getByRole('menuitem', { name: 'Choose gallery and entry' }).click()
    await expect(dialog(page)).toBeVisible()
    await dialog(page).getByTestId('model-adopt-cancel').click()
    await expect(dialog(page)).toHaveCount(0)
  })

  test('no gallery lists the model: the error is shown and nothing is checked', async ({ page }) => {
    const state = await setup(page, [legacy('qwen3-4b')], {
      modelReply: (action) => (action === 'adopt'
        ? { status: 422, json: { error: 'no configured gallery lists an entry for this model; name the gallery and the entry' } }
        : null),
    })
    await page.goto('/app/changes')
    await rowOf(page, 'qwen3-4b').getByTestId('model-adopt').click()
    await expect(toast(page)).toContainText('qwen3-4b could not be adopted: no configured gallery lists an entry for this model')
    await expect(dialog(page)).toHaveCount(0)
    expect(state.modelChecks).toBe(0)
    await expect(rowOf(page, 'qwen3-4b').getByTestId('model-adopt')).toBeEnabled()
  })

  test('only a legacy unknown model has Adopt', async ({ page }) => {
    await setup(page, [
      legacy('a-legacy'),
      modelItem('b-unreadable', 'unknown', { reason: 'unreadable', availableDigest: '' }),
      modelItem('c-notchecked', 'unknown', { reason: 'not-checked', availableDigest: '' }),
      modelItem('d-update', 'update-available'),
      modelItem('e-held', 'held', { held: true }),
      modelItem('f-gone', 'gone'),
      modelItem('g-current', 'up-to-date'),
    ])
    await page.goto('/app/changes')
    await expect(rowOf(page, 'a-legacy').getByTestId('model-adopt')).toBeVisible()
    await page.getByTestId('updates-current-toggle').click()
    for (const name of ['b-unreadable', 'c-notchecked', 'd-update', 'e-held', 'f-gone', 'g-current']) {
      await expect(rowOf(page, name)).toBeVisible()
      await expect(rowOf(page, name).getByTestId('model-adopt')).toHaveCount(0)
    }
    await expect(page.getByTestId('model-adopt')).toHaveCount(1)
  })
})

test.describe('Changes page: adopt all', () => {
  const adoptCalls = (state) => state.modelCalls.filter(c => c.action === 'adopt')

  test('adopts every unknown model, sums up, and does not stop at the first failure', async ({ page }) => {
    const state = await setup(page, [legacy('a-ok'), legacy('b-ambiguous'), legacy('c-broken'), legacy('d-ok'), modelItem('e-current', 'up-to-date')], {
      onModelCheck: () => modelSnapshotOf([modelItem('a-ok', 'up-to-date'), legacy('b-ambiguous'), legacy('c-broken'), modelItem('d-ok', 'up-to-date'), modelItem('e-current', 'up-to-date')]),
      modelReply: (action, name) => {
        if (action !== 'adopt') return null
        if (name === 'b-ambiguous') return { status: 409, json: { error: 'name the gallery', code: 'adopt_needs_input', candidates: ['localai@b-ambiguous', 'community@b-ambiguous'] } }
        if (name === 'c-broken') return { status: 422, json: { error: 'the model has no record of a gallery install' } }
        return null
      },
    })
    await page.goto('/app/changes')
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (4)')
    await page.getByTestId('updates-adopt-all').click()
    const summary = page.getByTestId('model-adopt-summary')
    await expect(summary).toContainText('Adopted 2, need your choice 1, failed 1.')
    expect(adoptCalls(state).map(c => c.name).sort()).toEqual(['a-ok', 'b-ambiguous', 'c-broken', 'd-ok'])
    expect(adoptCalls(state).every(c => Object.keys(c.body).length === 0)).toBe(true)
    expect(state.modelChecks).toBe(1)
    await expect(summary.locator('[data-kind="input"]')).toHaveAttribute('data-name', 'b-ambiguous')
    await expect(summary.locator('[data-kind="failed"]')).toContainText('c-broken failed: the model has no record of a gallery install')
    await expect(rowOf(page, 'a-ok')).toHaveCount(0)
    await expect(rowOf(page, 'b-ambiguous').getByTestId('model-adopt')).toHaveText('Retry adopt')
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (2)')

    await test.step('the leftovers are retried, and the one that needs a choice gets the picker', async () => {
      await page.getByTestId('updates-adopt-retry').click()
      await expect(summary).toContainText('Adopted 0, need your choice 1, failed 1.')
      expect(adoptCalls(state).map(c => c.name).sort()).toEqual(['a-ok', 'b-ambiguous', 'b-ambiguous', 'c-broken', 'c-broken', 'd-ok'])
      await rowOf(page, 'b-ambiguous').getByTestId('model-adopt').click()
      await expect(dialog(page).getByTestId('model-adopt-option')).toHaveCount(2)
    })
  })

  test('limits how many adoptions run at once', async ({ page }) => {
    let running = 0
    let peak = 0
    const names = ['m1', 'm2', 'm3', 'm4', 'm5', 'm6']
    await setup(page, names.map(n => legacy(n)))
    await page.route(/\/api\/models\/[^/]+\/adopt$/, async (route) => {
      running += 1
      peak = Math.max(peak, running)
      await new Promise(resolve => setTimeout(resolve, 150))
      running -= 1
      return route.fulfill({ json: { name: 'x', gallery: 'localai', entry: 'x', filesMatch: true } })
    })
    await page.goto('/app/changes')
    await page.getByTestId('updates-adopt-all').click()
    await expect(page.getByTestId('model-adopt-summary')).toContainText('Adopted 6')
    expect(peak).toBeGreaterThan(1)
    expect(peak).toBeLessThanOrEqual(3)
  })
})

test.describe('Changes page: dismiss and restore', () => {
  test('a dismissed model leaves the list and every count, is kept on the server, and can be restored', async ({ page }) => {
    const state = await setup(page, [legacy('qwen3-4b'), legacy('other-model'), modelItem('needs-update', 'update-available')])
    await page.goto('/app/changes')
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (2)')
    const row = rowOf(page, 'qwen3-4b')
    await row.getByRole('button', { name: 'More actions for qwen3-4b' }).click()
    await page.getByRole('menuitem', { name: 'Dismiss (do not track)' }).click()
    await expect(rowOf(page, 'qwen3-4b')).toHaveCount(0)
    expect(state.dismissCalls).toEqual([{ names: ['qwen3-4b'], dismissed: true }])
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (1)')
    await expect(page.getByTestId('updates-dismissed')).toContainText('Not tracked: 1')
    await expect(page.getByTestId('model-adopt')).toHaveCount(1)

    await test.step('it survives a reload, as the server keeps it', async () => {
      await page.reload()
      await expect(rowOf(page, 'qwen3-4b')).toHaveCount(0)
      await expect(page.getByTestId('updates-dismissed')).toContainText('Not tracked: 1')
    })

    await test.step('the list shows it, and Restore brings it back', async () => {
      await page.getByTestId('updates-dismissed-toggle').click()
      const dismissedRow = page.getByTestId('updates-dismissed-list').locator('[data-name="qwen3-4b"]')
      await expect(dismissedRow.getByTestId('model-adopt')).toBeVisible()
      await dismissedRow.getByTestId('model-restore').click()
      await expect(rowOf(page, 'qwen3-4b')).toBeVisible()
      await expect(page.getByTestId('updates-dismissed')).toHaveCount(0)
      expect(state.dismissCalls[1]).toEqual({ names: ['qwen3-4b'], dismissed: false })
    })
  })

  test('Dismiss all and Restore all work on every adoptable model at once', async ({ page }) => {
    const state = await setup(page, [legacy('a'), legacy('b'), modelItem('c-current', 'up-to-date')])
    await page.goto('/app/changes')
    await page.getByTestId('updates-dismiss-all').click()
    await expect(page.getByTestId('model-adopt')).toHaveCount(0)
    await expect(page.getByTestId('updates-adopt-all')).toHaveCount(0)
    expect(state.dismissCalls).toEqual([{ names: ['a', 'b'], dismissed: true }])
    await expect(page.getByTestId('updates-dismissed')).toContainText('Not tracked: 2')
    await page.getByTestId('updates-dismissed-toggle').click()
    await page.getByTestId('updates-restore-all').click()
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (2)')
    expect(state.dismissCalls[1]).toEqual({ names: ['a', 'b'], dismissed: false })
  })

  test('a dismissed model is in no badge, headline or count', async ({ page }) => {
    await setup(page, [legacy('a'), { ...legacy('b'), dismissed: true }, modelItem('c-update', 'update-available')])
    await page.goto('/app/changes')
    await expect(rowOf(page, 'b')).toHaveCount(0)
    await expect(page.getByTestId('updates-dismissed')).toContainText('Not tracked: 1')
    await expect(page.getByTestId('updates-adopt-all')).toContainText('Adopt all (1)')
    await expect(page.getByTestId('updates-filter-all')).toContainText('2')
  })
})

test.describe('Models page: adopt', () => {
  async function open(page, items, over = {}) {
    await mockLedger(page)
    const calls = { adopt: [], checks: 0 }
    let snapshot = modelSnapshotOf(items)
    await page.route('**/api/models/updates', route => route.fulfill({ json: snapshot }))
    await page.route('**/api/models/updates/check', (route) => {
      calls.checks += 1
      snapshot = { checkedAt: minutesAgo(0), sources: snapshot.sources, items: items.map(it => modelItem(it.name, 'up-to-date')) }
      return route.fulfill({ json: snapshot })
    })
    await page.route(/\/api\/models\/[^/]+\/adopt$/, (route) => {
      calls.adopt.push(route.request().postDataJSON())
      if (over.refuse) return route.fulfill({ status: over.refuse.status, json: over.refuse.json })
      return route.fulfill({ json: { name: 'kokoro-82m', gallery: 'localai', entry: 'kokoro-82m', filesMatch: true } })
    })
    await page.goto('/app/models?view=installed')
    await expect(page.locator('[data-testid="installed-models-rail-item"]').first()).toBeVisible({ timeout: 15_000 })
    await page.locator('[data-entity="kokoro-82m"]').click()
    return calls
  }
  const card = (page) => page.locator('[data-testid="installed-models-pane"]').getByTestId('model-update-card')

  test('the inspector adopts, checks and says so', async ({ page }) => {
    const calls = await open(page, [legacy('kokoro-82m')])
    await expect(card(page)).toContainText('Adopt it to get updates. Your config is not changed.')
    await card(page).getByTestId('model-card-adopt').click()
    await expect(toast(page)).toContainText('kokoro-82m adopted from gallery localai')
    expect(calls.adopt).toEqual([{}])
    expect(calls.checks).toBe(1)
    await expect(card(page)).toHaveAttribute('data-state', 'current')
    await expect(card(page).getByTestId('model-card-adopt')).toHaveCount(0)
  })

  test('several galleries open the choice in the Models page too', async ({ page }) => {
    const calls = await open(page, [legacy('kokoro-82m')], {
      refuse: { status: 409, json: { error: 'name the gallery', candidates: ['localai@kokoro-82m', 'community@kokoro-82m'] } },
    })
    await card(page).getByTestId('model-card-adopt').click()
    await expect(dialog(page)).toBeVisible()
    await expect(dialog(page).getByTestId('model-adopt-option')).toHaveCount(2)
    expect(calls.checks).toBe(0)
  })

  test('no Adopt on a model that is not unknown', async ({ page }) => {
    await open(page, [modelItem('kokoro-82m', 'update-available')])
    await expect(card(page)).toBeVisible()
    await expect(card(page).getByTestId('model-card-adopt')).toHaveCount(0)
  })

  test('a person who is not an administrator sees no Adopt and no update request is made', async ({ page }) => {
    await page.route('**/api/auth/status', route => route.fulfill({ json: { authEnabled: true, staticApiKeyRequired: false, providers: ['local'], hasUsers: true, registrationMode: 'approval', user: { id: 'u2', email: 'b@x', name: 'bob', role: 'user', provider: 'local', permissions: { chat: true } } } }))
    await mockLedger(page)
    const seen = []
    page.on('request', req => { if (/\/api\/models\/(updates|[^/]+\/adopt)/.test(req.url())) seen.push(req.url()) })
    await page.goto('/app/models?view=installed')
    await expect(page.locator('.sidebar')).toBeVisible()
    await page.waitForTimeout(800)
    expect(seen).toEqual([])
    await expect(page.getByTestId('model-card-adopt')).toHaveCount(0)
    await expect(page.getByTestId('model-adopt')).toHaveCount(0)
  })
})

test.describe('Models page: picker, retry and dismiss share the Updates state', () => {
  const card = (page) => page.locator('[data-testid="installed-models-pane"]').getByTestId('model-update-card')
  const railItem = (page, name) => page.locator(`[data-entity="${name}"]`)

  async function open(page, items, over = {}) {
    await mockLedger(page)
    const state = await mockUpdates(page, { snapshot: snapshotOf([]), models: modelSnapshotOf(items), ...over })
    await page.goto('/app/models?view=installed')
    await expect(page.locator('[data-testid="installed-models-rail-item"]').first()).toBeVisible({ timeout: 15_000 })
    return state
  }

  test('an unknown model carries an Adopt mark in the list, and a known one does not', async ({ page }) => {
    await open(page, [legacy('kokoro-82m'), modelItem('flux.1-schnell', 'up-to-date')])
    await expect(railItem(page, 'kokoro-82m').getByRole('img', { name: 'No gallery recorded, adopt it' })).toBeVisible()
    await expect(railItem(page, 'flux.1-schnell').getByRole('img', { name: /adopt/i })).toHaveCount(0)
  })

  test('a failed adoption keeps Retry adopt and opens the same picker as the Changes page', async ({ page }) => {
    let attempts = 0
    const state = await open(page, [legacy('kokoro-82m')], {
      onModelCheck: adopted('kokoro-82m'),
      entries: [{ name: 'kokoro-82m', gallery: 'community', description: '' }],
      modelReply: (action, _name, body) => {
        if (action !== 'adopt') return null
        attempts += 1
        if (attempts === 1) return { status: 422, json: { error: 'no configured gallery lists an entry for this model; name the gallery and the entry', code: 'adopt_needs_input', candidates: [] } }
        return body.entry ? null : { status: 500, json: { error: 'boom' } }
      },
    })
    await railItem(page, 'kokoro-82m').click()
    await card(page).getByTestId('model-card-adopt').click()
    await expect(dialog(page)).toBeVisible()
    await expect(card(page).getByTestId('model-card-adopt-failure')).toContainText('Needs your choice')
    await expect(card(page).getByTestId('model-card-adopt')).toHaveText('Retry adopt')
    await dialog(page).getByTestId('model-adopt-gallery').selectOption('community')
    await dialog(page).getByRole('radio').check()
    await dialog(page).getByTestId('model-adopt-confirm').click()
    await expect(toast(page)).toContainText('kokoro-82m adopted from gallery community')
    expect(state.modelCalls.filter(c => c.action === 'adopt').map(c => c.body)).toEqual([{}, { gallery: 'community', entry: 'kokoro-82m' }])
    await expect(card(page)).toHaveAttribute('data-state', 'current')
  })

  test('the inspector dismisses and restores, with the state the Changes page reads', async ({ page }) => {
    const state = await open(page, [legacy('kokoro-82m')])
    await railItem(page, 'kokoro-82m').click()
    await card(page).getByTestId('model-card-dismiss').click()
    await expect(card(page).getByTestId('model-update-chip')).toContainText('Not tracked')
    await expect(railItem(page, 'kokoro-82m').getByRole('img', { name: /adopt/i })).toHaveCount(0)
    expect(state.dismissCalls).toEqual([{ names: ['kokoro-82m'], dismissed: true }])
    await expect(card(page).getByTestId('model-card-adopt')).toBeVisible()

    await page.goto('/app/changes')
    await expect(rowOf(page, 'kokoro-82m')).toHaveCount(0)
    await expect(page.getByTestId('updates-dismissed')).toContainText('Not tracked: 1')

    await page.goto('/app/models?view=installed')
    await railItem(page, 'kokoro-82m').click()
    await card(page).getByTestId('model-card-restore').click()
    await expect(card(page).getByTestId('model-card-dismiss')).toBeVisible()
    expect(state.dismissCalls[1]).toEqual({ names: ['kokoro-82m'], dismissed: false })
    await expect(railItem(page, 'kokoro-82m').getByRole('img', { name: 'No gallery recorded, adopt it' })).toBeVisible()
  })
})
