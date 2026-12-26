import { test, expect } from './coverage-fixtures.js'
import { mockAccess } from './access-fixtures.js'

// The disk prompt cache: the admin sees its state and clears it in Settings >
// Models in memory, and a user clears their own cached prompts in Account.
// The API is stubbed.

const GIB = 1024 ** 3

function statusFixture(state = 'on', { canReclaim = true } = {}) {
  return {
    enabled: true,
    shared: false,
    reclaim: { on: true },
    nodes: [{
      node: 'local',
      can_reclaim: canReclaim,
      bytes: 3 * GIB,
      files: 4,
      namespaces: 2,
      models: [{ model: 'qwen', model16: 'aaaaaaaaaaaaaaaa', bytes: 3 * GIB, files: 4 }],
      status: {
        state,
        cache_bytes: 3 * GIB,
        free_bytes: state === 'on' ? 80 * GIB : 4 * GIB,
        total_bytes: 200 * GIB,
        low_watermark_bytes: 30 * GIB,
        critical_watermark_bytes: 10 * GIB,
        max_bytes: 20 * GIB,
        effective_cap_bytes: 20 * GIB,
        shares_models_disk: true,
        reclaimed: state === 'on' ? undefined : { at: 1, files: 2, bytes: GIB },
      },
    }],
  }
}

// What the reclaimer reports for a dry run and for a real run.
function reclaimReport(dryRun) {
  return {
    dry_run: dryRun, free_before: 4 * GIB, free_after: 36 * GIB, low: 30 * GIB, target: 33 * GIB, freed: 32 * GIB, met: true,
    tiers: [],
    items: [
      { tier: 'staging', id: 'localai-oci-abc', size: 20 * GIB, reason: 'abandoned download staging', deleted: !dryRun },
      { tier: 'prompt_cache', id: 'llama-cpp/aaaa-bbbb/x.cache', size: 12 * GIB, reason: 'least_recently_used', deleted: !dryRun },
    ],
  }
}

async function mockPromptCache(page, state, opts) {
  const calls = []
  await page.route('**/api/prompt-cache', route => route.fulfill({ json: statusFixture(state, opts) }))
  await page.route('**/api/prompt-cache/reclaim', route => {
    const body = route.request().postDataJSON()
    calls.push({ method: route.request().method(), path: '/api/prompt-cache/reclaim', dry_run: body.dry_run })
    return route.fulfill({ json: reclaimReport(body.dry_run) })
  })
  await page.route('**/api/prompt-cache/clear', route => {
    calls.push({ method: route.request().method(), path: '/api/prompt-cache/clear' })
    return route.fulfill({ json: { files: 4, bytes: 3 * GIB } })
  })
  await page.route('**/api/prompt-cache/mine', route => {
    calls.push({ method: route.request().method(), path: '/api/prompt-cache/mine' })
    return route.fulfill({ json: { files: 2, bytes: GIB } })
  })
  return calls
}

test.describe('Disk prompt cache', () => {
  test('Settings shows the state of the cache and clears it after a confirmation', async ({ page }) => {
    const calls = await mockPromptCache(page, 'on')
    await page.goto('/app/settings?group=memory')
    const panel = page.getByTestId('settings-prompt-cache')
    await expect(panel).toBeVisible()
    await expect(panel.getByTestId('prompt-cache-state')).toHaveText('On')
    await expect(panel).toContainText('3 GB in 4 entries')
    await expect(panel).toContainText('shares the disk with the models')
    await expect(panel.getByTestId('prompt-cache-message')).toHaveCount(0)

    await panel.getByTestId('prompt-cache-clear').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Clear' }).click()
    await expect(page.getByText('Cleared 4 cached prompts')).toBeVisible()
    expect(calls).toEqual([{ method: 'POST', path: '/api/prompt-cache/clear' }])
  })

  test('Settings says why a paused cache writes nothing', async ({ page }) => {
    await mockPromptCache(page, 'paused_low_disk')
    await page.goto('/app/settings?group=memory')
    const panel = page.getByTestId('settings-prompt-cache')
    await expect(panel.getByTestId('prompt-cache-state')).toHaveText('Paused: low disk')
    await expect(panel.getByTestId('prompt-cache-message')).toContainText('under the low mark')
  })

  test('a paused cache shows a banner with the numbers, and frees space after a dry run and a confirmation', async ({ page }) => {
    const calls = await mockPromptCache(page, 'paused_low_disk')
    await page.goto('/app/settings?group=memory')
    const banner = page.getByTestId('prompt-cache-banner')
    await expect(banner).toBeVisible()
    await expect(banner).toContainText('Free 26 GB on this server: disk prompt cache paused')
    const numbers = banner.getByTestId('prompt-cache-banner-numbers')
    await expect(numbers).toContainText('Free: 4 GB of 200 GB')
    await expect(numbers).toContainText('Low mark: 30 GB (critical: 10 GB), short by 26 GB')
    await expect(banner.getByTestId('prompt-cache-banner-cause')).toHaveText('LocalAI freed 1 GB of its own files, which was not enough.')
    // The switches and the link to the section that holds them.
    await expect(banner.getByTestId('prompt-cache-banner-switches')).toContainText('Automatic reclaim is on.')
    await expect(banner.getByTestId('prompt-cache-edit-settings')).toHaveAttribute('href', /group=memory#settings-field-prompt_cache_disk_reclaim/)
    await expect(banner.getByTestId('prompt-cache-reclaim-on')).toHaveCount(0)
    await expect(banner).toContainText('never deletes a model you installed')

    await banner.getByTestId('prompt-cache-free-space').click()
    const plan = page.getByTestId('prompt-cache-reclaim-plan')
    await expect(plan).toBeVisible()
    await expect(plan.getByTestId('prompt-cache-reclaim-staging')).toContainText('Download leftovers: 1 item, 20 GB')
    await expect(plan.getByTestId('prompt-cache-reclaim-prompt_cache')).toContainText('Cached prompts: 1 item, 12 GB')
    await expect(plan).toContainText('brings the disk above the low mark')
    // The dry run deleted nothing yet.
    expect(calls).toEqual([{ method: 'POST', path: '/api/prompt-cache/reclaim', dry_run: true }])

    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete and free space' }).click()
    await expect(page.getByText('Freed 32 GB in 2 files.')).toBeVisible()
    expect(calls.at(-1)).toEqual({ method: 'POST', path: '/api/prompt-cache/reclaim', dry_run: false })
  })

  test('the banner of a paused cache has no button where the server cannot run the reclaimer', async ({ page }) => {
    await mockPromptCache(page, 'disabled_disk_full', { canReclaim: false })
    await page.goto('/app/settings?group=memory')
    const banner = page.getByTestId('prompt-cache-banner')
    await expect(banner).toContainText('disk prompt cache off')
    await expect(banner.getByTestId('prompt-cache-free-space')).toHaveCount(0)
    // A node runs its own reclaimer: the banner says so and links to its page
    // when the server gave the node id.
    await expect(banner).toContainText('this server cannot start it')
    await expect(banner.getByTestId('prompt-cache-edit-settings')).toBeVisible()
  })

  test('the link to the reclaim settings opens the disclosure that holds the field', async ({ page }) => {
    await mockPromptCache(page, 'paused_low_disk')
    await page.goto('/app/settings?group=memory#settings-field-prompt_cache_disk_reclaim')
    await expect(page.locator('#settings-field-prompt_cache_disk_reclaim')).toBeInViewport()
  })

  test('a running cache has no banner', async ({ page }) => {
    await mockPromptCache(page, 'on')
    await page.goto('/app/settings?group=memory')
    await expect(page.getByTestId('settings-prompt-cache')).toBeVisible()
    await expect(page.getByTestId('prompt-cache-banner')).toHaveCount(0)
  })

  test('the settings of the cache are in their own block', async ({ page }) => {
    await mockPromptCache(page, 'on')
    await page.goto('/app/settings?group=memory')
    await expect(page.getByRole('heading', { name: 'Disk prompt cache' })).toBeVisible()
    await expect(page.getByText('Keep long prompts on disk')).toBeVisible()
  })

  test('a user clears their own cached prompts in Account', async ({ page }) => {
    await mockAccess(page)
    const calls = await mockPromptCache(page, 'on')
    await page.goto('/app/account?tab=cache')
    const tab = page.getByTestId('account-prompt-cache')
    await expect(tab).toContainText('Incognito chats are never written to disk')
    await tab.getByTestId('account-prompt-cache-clear').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Clear my cached prompts' }).click()
    await expect(page.getByText('Cleared 2 cached prompts.')).toBeVisible()
    expect(calls).toEqual([{ method: 'DELETE', path: '/api/prompt-cache/mine' }])
  })
})
