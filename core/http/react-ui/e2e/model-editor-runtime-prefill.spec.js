import { test, expect } from './coverage-fixtures.js'
import { CONFIGS, MODEL, SCHEMA, loadedModel, mockRuntime } from './engine-runtime-fixtures.js'

// The prefill budget of llama.cpp as one plain choice in Runtime tuning:
// Default (shown as what it resolves to), On (auto) or Off (0), with the
// tokens per step in a box for experts while it is on.

const field = (page, id) => page.getByTestId(`rt-${id}`)
const save = page => page.getByTestId('editor-save')
const lastPatch = state => state.patches[state.patches.length - 1]?.patch
const ID = 'options-prefill_budget'
// The default of this build, as the server's table says it.
const DEFAULT_ON = SCHEMA.flags.find(f => f.key === 'prefill_budget').default === 'auto'
const DEFAULT_WORDS = DEFAULT_ON ? 'Default (On)' : 'Default (Off)'
const budgetReport = (state, set_by = 'default') => ({
  devices: [], switches: [{ option: 'prefill_budget', state, set_by, ...(state === 'on' ? { detail: 'auto' } : {}) }],
})

async function open(page, name = MODEL, options = {}) {
  const state = await mockRuntime(page, options)
  await page.goto(`/app/model-editor/${name}`)
  await expect(page.locator('h1', { hasText: 'Model Editor' })).toBeVisible({ timeout: 15_000 })
  await expect(field(page, `${ID}-field`)).toBeVisible({ timeout: 10_000 })
  return state
}

test.describe('Runtime tuning: keep other chats responsive', () => {
  test('says what it does, shows the default as what it resolves to, and writes auto or 0', async ({ page }) => {
    const state = await open(page)
    const box = field(page, `${ID}-field`)
    await expect(box).toContainText('Keep other chats responsive while long prompts are read')
    await expect(field(page, `${ID}-tradeoff`)).toContainText('other chats freeze less')
    await expect(field(page, `${ID}-tradeoff`)).toContainText('total speed drops')
    await expect(field(page, `${ID}-`)).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, `${ID}-`)).toHaveText(DEFAULT_WORDS)
    // The box for experts shows only while the budget is on.
    await expect(field(page, ID)).toHaveCount(DEFAULT_ON ? 1 : 0)

    await field(page, `${ID}-auto`).click()
    await expect(field(page, `${ID}-auto`)).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, ID)).toHaveValue('')
    await expect(field(page, ID)).toHaveAttribute('placeholder', 'Adapts to the load')
    // A word is refused in the box: the named values are the choices above.
    await field(page, ID).fill('fast')
    await expect(field(page, `${ID}-error`)).toBeVisible()
    await field(page, ID).fill('768')
    await expect(field(page, `${ID}-error`)).toHaveCount(0)
    await expect(field(page, `${ID}-auto`)).toHaveAttribute('aria-checked', 'true')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true', 'prefill_budget:768'])

    // An empty box goes back to On with the adaptive budget; Off hides the box.
    await field(page, ID).fill('')
    await expect(field(page, `${ID}-auto`)).toHaveAttribute('aria-checked', 'true')
    await field(page, `${ID}-0`).click()
    await expect(field(page, `${ID}-0`)).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, ID)).toHaveCount(0)
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(2)
    expect(lastPatch(state).options).toEqual(['keep_me:true', 'prefill_budget:0'])

    // The default removes the entry.
    await field(page, `${ID}-`).click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(3)
    expect(lastPatch(state).options).toEqual(['keep_me:true'])
  })

  test('the default follows the loaded model and paged serving', async ({ page }) => {
    const state = await open(page, MODEL, { loaded: loadedModel(budgetReport('on')) })
    await expect(field(page, `${ID}-`)).toHaveText('Default (On)')
    await expect(field(page, ID)).toHaveValue('')
    // Paged serving off in the draft: no budget, whatever was loaded.
    await field(page, 'options-paged_kv-false').click()
    await expect(field(page, `${ID}-`)).toHaveText('Default (Off)')
    await expect(field(page, ID)).toHaveCount(0)
    await field(page, 'options-paged_kv-').click()
    await expect(field(page, `${ID}-`)).toHaveText('Default (On)')
    // A load that ran with the budget off says so.
    state.loaded = loadedModel(budgetReport('off'))
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
    await expect(field(page, `${ID}-`)).toHaveText('Default (Off)')
  })

  test('a model that set the budget keeps the schema words for the default', async ({ page }) => {
    const configs = { ...CONFIGS, 'set-lab': 'name: set-lab\nbackend: llama-cpp\nparameters:\n  model: s.gguf\noptions:\n  - max_prefill_tokens:512\n' }
    await open(page, 'set-lab', { configs, loaded: [{ id: 'set-lab', backend: 'llama-cpp', engine_defaults: budgetReport('on', 'model') }] })
    await expect(field(page, `${ID}-auto`)).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, ID)).toHaveValue('512')
    await expect(field(page, `${ID}-`)).toHaveText(DEFAULT_WORDS)
  })

  test('fits a 390 px wide screen', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await open(page)
    await field(page, `${ID}-auto`).click()
    const box = field(page, `${ID}-field`)
    await box.scrollIntoViewIfNeeded()
    const { field: f, choice, page: p } = await page.evaluate((id) => {
      const el = document.querySelector(`[data-testid="rt-${id}-field"]`)
      const seg = document.querySelector(`[data-testid="rt-${id}-choice"]`)
      return {
        field: el.getBoundingClientRect().right,
        choice: seg.scrollWidth - seg.clientWidth,
        page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      }
    }, ID)
    expect(f).toBeLessThanOrEqual(390)
    expect(choice).toBeLessThanOrEqual(0)
    expect(p).toBeLessThanOrEqual(0)
  })
})
