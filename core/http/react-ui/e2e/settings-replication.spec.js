import { test, expect } from './coverage-fixtures.js'
import { mockSettings } from './settings-fixtures.js'

const stamp = '2026-01-02T08:30:00Z'
const receipt = { id: 'a'.repeat(64), created: stamp, verified: stamp, bytes: 100, version: 1, format: 'tree', mode: 'inventory', references: 3 }
const policy = { mode: 'full', required: true, interval_seconds: 60, retention_days: 30 }

async function open(page, overrides = {}, search = '') {
  await mockSettings(page)
  const section = page.getByTestId('settings-replication')
  const datasets = [
    { id: 'core.models', name: 'Models', modes: ['off', 'inventory', 'selected', 'full'], policy: { ...policy, required: false, mode: 'inventory' }, receipt, last_success: stamp },
    { id: 'core.addons', name: 'Add-ons', modes: ['off', 'full'], policy },
    { id: 'addons.notes', name: 'Notes', modes: ['off', 'full'], policy, dependencies: ['core.addons'] },
  ]
  const state = {
    configured: true, revision: 2, last_activation: stamp, datasets,
    settings: { enabled: true, protect_writes: true, grace_seconds: 900, verify_hours: 24,
      policies: Object.fromEntries(datasets.map(row => [row.id, row.policy])) },
    ...overrides,
  }
  const actions = []
  await page.route('**/api/replication', route => {
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON()
      actions.push(body)
      state.revision++
      state.settings = body.settings
      for (const row of state.datasets) row.policy = state.settings.policies[row.id]
    }
    return route.fulfill({ json: state })
  })
  await page.route('**/api/replication/run', route => {
    actions.push(route.request().postDataJSON())
    return route.fulfill({ status: 202 })
  })
  await page.route('**/api/replication/history?**', route => route.fulfill({ json: [{ ...receipt, pinned: true }] }))
  await page.goto('/app/settings?group=replication' + search)
  await expect(section).toBeVisible()
  return { section, state, actions }
}

test.describe('Replication settings', () => {
  test('shows local pairing instructions until an operator supplies a receiver', async ({ page }) => {
    const { section } = await open(page, { configured: false })
    await expect(section).toContainText('local-ai replication init')
    await expect(section).toContainText('LOCALAI_REPLICATION_TOKEN_FILE')
    await expect(section.getByRole('switch')).toHaveCount(0)
  })

  test('distinguishes inventory, saves scoped paths with a revision, requests a check and reads history', async ({ page }) => {
    const { section, actions } = await open(page)
    await expect(section.getByTestId('replication-activation')).toContainText('Recovery set confirmed')
    const row = section.getByTestId('replication-core.models')
    await expect(row.locator('summary')).not.toContainText('Verified')
    await row.locator('summary').click()
    await expect(row).toContainText('Files recorded by reference')
    await row.getByRole('combobox').selectOption('selected')
    await row.getByRole('textbox').fill('weights/private.gguf\n\n encoder \n')
    await section.getByLabel('Grace period (seconds)').fill('30')
    await expect(section.getByRole('button', { name: 'Verify now' })).toBeDisabled()
    await section.getByRole('button', { name: 'Save changes' }).click()
    await expect(section).toContainText('Settings saved')
    expect(actions[0].revision).toBe(2)
    expect(actions[0].settings.grace_seconds).toBe(30)
    expect(actions[0].settings.policies['core.models'].paths).toEqual(['weights/private.gguf', 'encoder'])
    await section.getByRole('button', { name: 'Verify now' }).click()
    await expect(section).toContainText('Request queued')
    expect(actions[1]).toEqual({ action: 'verify' })
    await row.getByRole('button', { name: 'Recovery points' }).click()
    await expect(row.locator('li')).toContainText(receipt.id)
    await expect(row.locator('li')).toContainText('Pinned')
  })

  test('focuses an add-on, explains the write block and prevents a missing dependency on mobile', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    const { section } = await open(page, { write_blocked: true }, '&addon=notes')
    await expect(section).toContainText('Writes are paused')
    await expect(section.locator('details').first()).toHaveAttribute('open', '')
    const parent = section.getByTestId('replication-core.addons')
    await parent.locator('summary').click()
    await parent.getByRole('combobox').selectOption('off')
    await expect(section).toContainText('Recovering this dataset requires core.addons')
    await expect(section.getByRole('button', { name: 'Save changes' })).toBeDisabled()
    await section.getByRole('button', { name: 'Discard' }).click()
    await expect(parent.getByRole('combobox')).toHaveValue('full')
    await expect.poll(() => section.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  })

  test('saves continuous replication per dataset and distinguishes it from a confirmed WAL stream', async ({ page }) => {
    const { section, actions } = await open(page, {
      datasets: [{ id: 'core.addons', modes: ['off', 'full'], policy, receipt: { ...receipt, mode: 'full', sqlite_streams: 2 } }],
    })
    const row = section.getByTestId('replication-core.addons')
    await row.locator('summary').click()
    await expect(row).toContainText('SQLite databases using Litestream · 2')
    await row.getByRole('switch', { name: 'Continuous replication' }).click()
    await expect(row.getByLabel('Rescan interval (seconds)')).toHaveValue('60')
    await section.getByRole('button', { name: 'Save changes' }).click()
    await expect(section).toContainText('Settings saved')
    expect(actions[0].settings.policies['core.addons']).toMatchObject({ continuous: true, interval_seconds: 60, mode: 'full' })
    expect(actions[0].settings.policies['core.models'].continuous).toBeUndefined()
    await expect(row.locator('summary')).toContainText('Continuous replication')
  })

  test('explains publication and pairing failures in the current language', async ({ page }) => {
    const { section } = await open(page, {
      error: 'cannot publish recovery set',
      datasets: [{
        id: 'core.addons', name: 'Add-ons', modes: ['off', 'full'], policy,
        last_error: 'receiver rejected pairing token',
      }],
    }, '&lng=it')
    await expect(section).toContainText('Il ricevitore non ha potuto pubblicare il set di ripristino.')
    const owner = section.getByTestId('replication-core.addons')
    await owner.locator('summary').click()
    await expect(owner).toContainText('Il ricevitore ha rifiutato il token di associazione.')
    await expect(owner).not.toContainText('receiver rejected pairing token')
  })

  test('preserves an unsaved draft and requires a reload when the policy revision changes', async ({ page }) => {
    const { section, state } = await open(page)
    const grace = section.getByLabel('Grace period (seconds)')
    await grace.fill('15')
    state.revision++
    state.settings.grace_seconds = 45
    await expect(section).toContainText('Discard your draft to reload.', { timeout: 12000 })
    await expect(grace).toHaveValue('15')
    await expect(section.getByRole('button', { name: 'Save changes' })).toBeDisabled()
    await section.getByRole('button', { name: 'Discard' }).click()
    await expect(grace).toHaveValue('45')
  })
})
