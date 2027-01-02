import { test, expect } from './coverage-fixtures.js'
import {
  ALL_EXPERTS, CONFIGS, DISCRETE_DEFAULTS, GB10_DEFAULTS, INKLING_COMMAND, INKLING_OT, MIXED_COMMAND, MODEL, NVIDIA_DEFAULTS,
  loadedModel, mockRuntime, SCHEMA, sw, THOR_DEFAULTS, MTP_DRAFTING,
} from './engine-runtime-fixtures.js'

// Counts of the schema fixture, so a new switch does not need new numbers here.
const rowSteps = (id) => SCHEMA.speed_rows.find(r => r.id === id).switches.length
const otherCount = SCHEMA.flags.filter(f => f.group === 'localai_patches' && !SCHEMA.speed_rows.some(r => r.max_key === f.key || r.switches.some(s => s.key === f.key))).length
const switchCount = SCHEMA.flags.filter(f => f.group === 'localai_patches' && !SCHEMA.speed_rows.some(r => r.max_key === f.key)).length

// The Runtime tuning section of the model editor for the first engine,
// llama.cpp: the settings of a
// llama-cpp model as fields built from the server's schema, the tensor
// placement picker, whole-setup presets, the command preview, pasting a
// llama-server command and the raw options. The /api/engines routes answer
// with saved outputs of the real handlers; model-editor-runtime-real.spec.js
// runs the same flows against the handlers themselves.

const section = page => page.getByTestId('runtime')
const save = page => page.getByTestId('editor-save')
const field = (page, id) => page.getByTestId(`rt-${id}`)
const lastPatch = state => state.patches[state.patches.length - 1]?.patch

async function open(page, name = MODEL, options = {}) {
  const state = await mockRuntime(page, options)
  await page.goto(`/app/model-editor/${name}`)
  await expect(page.locator('h1', { hasText: 'Model Editor' })).toBeVisible({ timeout: 15_000 })
  return state
}

async function ready(page) {
  await expect(field(page, 'context_size')).toBeVisible({ timeout: 10_000 })
}

test.describe('Runtime tuning: when it shows', () => {
  test('a llama-cpp model gets the section, with every field and its flag', async ({ page }) => {
    await open(page)
    await ready(page)
    await expect(page.getByTestId('rail-runtime')).toBeVisible()
    await expect(page.getByTestId('runtime-engine')).toHaveText('llama.cpp')
    for (const g of ['memory', 'speed', 'placement', 'sampling', 'template', 'advanced']) {
      await expect(page.getByTestId(`rt-group-${g}`)).toBeVisible()
    }
    const flags = {
      context_size: '--ctx-size', gpu_layers: '-ngl', 'options-parallel': '-np', flash_attention: '-fa',
      cache_type_k: '-ctk', cache_type_v: '-ctv', 'options-ubatch': '-ub', threads: '-t',
      'options-threads_batch': '-tb', 'options-fit': '-fit', 'options-no_op_offload': '--no-op-offload',
      'parameters-temperature': '--temp', 'parameters-top_p': '--top-p', 'parameters-top_k': '--top-k',
      'parameters-min_p': '--min-p', 'options-use_jinja': '--jinja', 'parameters-batch': '-b',
    }
    // The flags are hidden until asked for, and the choice is kept.
    await expect(page.getByTestId('rt-context_size-flag')).toBeHidden()
    await page.getByTestId('rt-flags-toggle').click()
    for (const [id, flag] of Object.entries(flags)) {
      await expect(page.getByTestId(`rt-${id}-flag`), id).toHaveText(flag)
    }
    await expect(page.getByTestId('rt-context_size-flag')).toBeVisible()
    await page.reload()
    await expect(page.getByTestId('rt-context_size-flag')).toBeVisible({ timeout: 15_000 })
    await expect(page.getByTestId('rt-load-mode')).toHaveValue('default')
    await expect(page.getByTestId('rt-load-mode-field')).toContainText('--load-mode')
    await expect(field(page, 'context_size')).toHaveValue('8192')
  })

  test('context size appears once with its VRAM estimate in Runtime tuning', async ({ page }) => {
    await mockRuntime(page)
    await page.route('**/api/models/vram-estimate', route => route.fulfill({ json: { vram_display: '4 GB' } }))
    await page.goto(`/app/model-editor/${MODEL}`)
    await ready(page)
    await expect(page.locator('input.cfr-num')).toHaveCount(0)
    await expect(field(page, 'context_size-field')).toContainText('4 GB VRAM')
  })

  test('a model on another backend has no section', async ({ page }) => {
    await open(page, 'vllm-model')
    await expect(page.getByTestId('editor-save')).toBeVisible()
    await expect(page.getByTestId('editor-placement')).toHaveCount(0)
    await expect(section(page)).toHaveCount(0)
    await expect(page.getByTestId('rail-runtime')).toHaveCount(0)
  })

  test('a model with no backend resolves to llama.cpp and gets it', async ({ page }) => {
    await open(page, 'no-backend')
    await ready(page)
  })

  test('the section waits for the schema with a placeholder', async ({ page }) => {
    await open(page, MODEL, { schema: 'slow', slowMs: 2500 })
    await expect(page.getByTestId('runtime-loading')).toBeVisible()
    await ready(page)
    await expect(page.getByTestId('runtime-loading')).toHaveCount(0)
  })

  test('a schema error says so, points to the YAML editor and can retry', async ({ page }) => {
    const state = await open(page, MODEL, { schema: 'error' })
    const callout = page.getByTestId('runtime-schema-error')
    await expect(callout).toBeVisible()
    await expect(page.locator('input.cfr-num')).toHaveValue('8192')
    await expect(callout).toContainText('Runtime tuning is not available.')
    await expect(callout).toContainText('settings table unavailable')
    await expect(callout).toContainText('as text in the other tab')
    await page.getByTestId('runtime-open-yaml').click()
    await expect(page.locator('.cm-content')).toContainText('name: moe-lab')
    await page.getByRole('button', { name: 'Interactive' }).click()
    state.schema = 'ok'
    await page.getByTestId('runtime-retry').click()
    await ready(page)
    await expect(page.locator('input.cfr-num')).toHaveCount(0)
  })
})

test.describe('Runtime tuning: context size', () => {
  const preset = (page, id) => page.getByTestId(`rt-context_size-preset-${id}`)

  test('the presets and the box are one value at the top of the quick setup', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await expect(page.getByTestId('rt-quick').getByTestId('rt-context_size-field')).toBeVisible()
    await expect(page.getByTestId('rt-group-memory').getByTestId('rt-context_size')).toHaveCount(0)
    await expect(page.getByTestId('rt-context_size')).toHaveCount(1)
    await expect(preset(page, '8192')).toHaveAttribute('aria-checked', 'true')

    await preset(page, '32768').click()
    await expect(field(page, 'context_size')).toHaveValue('32768')
    // A typed value that is no preset checks none of them.
    await field(page, 'context_size').fill('20000')
    await expect(page.getByTestId('rt-context_size-presets').locator('[aria-checked="true"]')).toHaveCount(0)
    await preset(page, '16384').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).context_size).toBe(16384)
  })

  test('Default unsets the key and replaces text that does not validate', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await field(page, 'context_size').fill('12.5')
    await expect(save(page)).toBeDisabled()
    await preset(page, 'default').click()
    await expect(field(page, 'context_size')).toHaveValue('')
    await expect(page.getByTestId('rt-context_size-error')).toHaveCount(0)
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).context_size).toBeNull()
  })
})

test.describe('Runtime tuning: segmented switchers with long labels', () => {
  for (const width of [390, 900, 1280]) {
    test(`no label is drawn outside its button in Italian at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 })
      await page.addInitScript(() => localStorage.setItem('localai-language', 'it'))
      await mockRuntime(page)
      await page.goto(`/app/model-editor/${MODEL}`)
      await ready(page)
      await expect(page.getByTestId('rt-options-grammar_engine')).toBeVisible()
      const spilled = await page.getByTestId('runtime').evaluate(root => [...root.querySelectorAll('.ui-seg')].flatMap(seg => {
        const tray = seg.getBoundingClientRect()
        return [...seg.children]
          .filter(b => b.scrollWidth > b.clientWidth + 1 || b.getBoundingClientRect().right > tray.right + 1)
          .map(b => `${seg.dataset.testid}: ${b.textContent}`)
      }))
      expect(spilled).toEqual([])
    })
  }
})

test.describe('Runtime tuning: fields', () => {
  test('edits write the YAML keys and the options entries on save', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await expect(save(page)).toBeDisabled()
    await field(page, 'context_size').fill('32768')
    await field(page, 'threads').fill('6')
    await field(page, 'options-ubatch').fill('64')
    await field(page, 'flash_attention-on').click()
    await field(page, 'cache_type_k').selectOption('q8_0')
    await field(page, 'options-use_jinja-true').click()
    await field(page, 'options-fit-off').click()
    await field(page, 'options-no_op_offload-true').click()
    await page.locator('#rt-parameters-top_p').fill('0.9')
    await field(page, 'parameters-temperature').fill('0.7')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    const patch = lastPatch(state)
    expect(patch).toMatchObject({
      context_size: 32768, threads: 6, flash_attention: 'on', cache_type_k: 'q8_0',
      parameters: { temperature: 0.7, top_p: 0.9 },
    })
    expect(patch.options).toEqual(['keep_me:true', 'ubatch:64', 'use_jinja:true', 'fit:off', 'no_op_offload:true'])
  })

  test('disk streaming is a Memory setting of Auto, On and Off that writes fit_stream and says what Off does', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    const streaming = field(page, 'options-fit_stream-field')
    await expect(page.getByTestId('rt-group-memory')).toContainText('Disk streaming')
    await expect(streaming).toContainText('What to do when the model does not fit in system memory.')
    await expect(field(page, 'options-fit_stream-')).toHaveText('Default (Auto)')
    await expect(field(page, 'options-fit_stream-')).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, 'options-fit_stream-on')).toHaveText('On')
    await expect(field(page, 'options-fit_stream-off')).toHaveText('Off')
    // The rest of the hint, the default of the instance and the promise not to write, is under More.
    await streaming.locator('summary').click()
    await expect(streaming).toContainText('LOCALAI_FIT_STREAM')
    await expect(streaming).toContainText('never writes to it')
    // It is a setting of LocalAI's backend: no llama-server flag.
    await page.getByTestId('rt-flags-toggle').click()
    await expect(field(page, 'options-fit_stream-flag')).toHaveCount(0)

    await field(page, 'options-fit_stream-off').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true', 'fit_stream:off'])

    await field(page, 'options-fit_stream-').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(2)
    expect(lastPatch(state).options).toEqual(['keep_me:true'])
  })

  test('back to Default removes the setting from the file', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await field(page, 'context_size').fill('')
    await field(page, 'flash_attention-off').click()
    await field(page, 'flash_attention-').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).context_size).toBeNull()
    expect(lastPatch(state)).not.toHaveProperty('flash_attention')
  })

  test('text that does not validate is marked and blocks Save', async ({ page }) => {
    await open(page)
    await ready(page)
    await field(page, 'threads').fill('6')
    await expect(save(page)).toBeEnabled()
    await field(page, 'context_size').fill('12.5')
    await expect(page.getByTestId('rt-context_size-error')).toHaveText('Type a whole number.')
    await expect(field(page, 'context_size')).toHaveAttribute('aria-invalid', 'true')
    await expect(save(page)).toBeDisabled()
    await page.locator('#rt-parameters-top_p').fill('1.5')
    await expect(page.getByTestId('rt-parameters-top_p-field')).toContainText('Type a value from 0 to 1.')
    await field(page, 'context_size').fill('4096')
    await page.locator('#rt-parameters-top_p').fill('0.5')
    await expect(page.getByTestId('rt-context_size-error')).toHaveCount(0)
    await expect(save(page)).toBeEnabled()
  })

  test('the load mode writes mmap, mmlock and direct I/O', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-load-mode').selectOption('mmap_mlock')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state)).toMatchObject({ mmap: true, mmlock: true })
    await page.getByTestId('rt-load-mode').selectOption('direct_io')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(2)
    expect(lastPatch(state).options).toContain('direct_io:true')
    expect(lastPatch(state).mmap).toBeNull()
    expect(lastPatch(state).mmlock).toBeNull()
  })
})

// The single switches are folded until asked for.
const openSwitches = async (page) => {
  await page.getByTestId('rt-switches-toggle').click()
  await expect(page.getByTestId('rt-switches')).toHaveAttribute('open', '')
}
const level = (page, row, id) => page.getByTestId(`rt-speed-${row}-${id}`)
const rowOptions = (rowId) => SCHEMA.speed_rows.find(r => r.id === rowId).switches.map(s => s.key)
const maxOptions = (rowId) => SCHEMA.speed_rows.find(r => r.id === rowId).switches.filter(s => s.maximum).map(s => s.key)
// A report in which the Maximum level of the rows turned their steps on (Jetson Thor, GB10).
const withMaximum = (defaults, rows) => ({
  ...defaults,
  switches: defaults.switches.map(s => (rows.some(r => maxOptions(r).includes(s.option)) ? { ...s, state: 'on', set_by: 'maximum' } : s)),
})
const MEMORY_FIT = { status: 'unchanged', auto_layers: false, gpu_layers: 20, total_layers: 40, expert_host_layers: 0, fit_stream: 'auto', streaming: true, moe_cache_mib: 2048 }

test.describe('Runtime tuning: speed rows', () => {
  test('the quick setup has a row per outcome, each on Automatic, and the single switches are folded away', async ({ page }) => {
    await open(page)
    await ready(page)
    const speeds = page.getByTestId('rt-speeds')
    await expect(speeds).toContainText('Speed')
    for (const [row, title] of [['prompts', 'Faster prompts'], ['replies', 'Faster replies']]) {
      await expect(page.getByTestId(`rt-speed-${row}-set`)).toContainText(title)
      await expect(level(page, row, 'off')).toHaveText('Off')
      await expect(level(page, row, 'auto')).toHaveText('Automatic')
      await expect(level(page, row, 'max')).toHaveText('Maximum')
      await expect(level(page, row, 'auto')).toHaveAttribute('aria-checked', 'true')
    }
    // Nothing is loaded: the lines count the steps of the schema, and one line says how to learn more.
    await expect(page.getByTestId('rt-speed-prompts-line')).toHaveText(`Automatic: up to ${rowSteps('prompts')} steps, each on the hardware where it measured faster.`)
    await expect(page.getByTestId('rt-speed-replies-line')).toHaveText(`Automatic: up to ${rowSteps('replies')} steps, each on the hardware where it measured faster.`)
    await expect(page.getByTestId('rt-not-loaded')).toHaveText('Load the model to see what applies to this GPU.')
    // The row for models that run partly from disk waits for a model that does.
    await expect(page.getByTestId('rt-speed-larger_than_memory')).toHaveCount(0)
    // No patch, kernel or fusion in the words of a row.
    for (const row of ['prompts', 'replies']) await expect(page.getByTestId(`rt-speed-${row}-set`)).not.toContainText(/patch|kernel|fusion/i)
    // The 42 switches are in one fold, closed, and the old group is gone.
    await expect(page.getByTestId('rt-group-localai_patches')).toHaveCount(0)
    await expect(page.getByTestId('rt-switches-toggle')).toHaveText(`Advanced: individual switches (${switchCount})`)
    await expect(field(page, 'options-localai_pdl_stage-field')).toBeHidden()
  })

  test('Off writes every switch of the row false, Automatic removes them, and the other row is left alone', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await level(page, 'prompts', 'off').click()
    await expect(level(page, 'prompts', 'off')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-speed-prompts-line')).toHaveText('Off: every step of this row is off, as in plain llama.cpp.')
    await expect(page.getByTestId('rt-applied')).toContainText('Faster prompts: Off: 46 settings changed')
    await expect(level(page, 'replies', 'auto')).toHaveAttribute('aria-checked', 'true')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect([...lastPatch(state).options].sort()).toEqual(['keep_me:true', ...rowOptions('prompts').map(o => `${o}:false`)].sort())
    // Back to Automatic leaves nothing of the row in the file.
    await level(page, 'prompts', 'auto').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(2)
    expect(lastPatch(state).options).toEqual(['keep_me:true'])
  })

  test('Maximum writes the option of its row, no switch, and shows the measured line', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await level(page, 'prompts', 'max').click()
    await expect(page.getByTestId('rt-speed-prompts-line')).toContainText('Maximum turns its steps on only on the devices where they were measured')
    await expect(page.getByTestId('rt-speed-prompts-line')).toContainText('Output differs slightly: mean KL 0.006 to 0.014')
    await level(page, 'replies', 'max').click()
    await expect(page.getByTestId('rt-speed-replies-line')).toContainText('Output can differ in the last bits')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect([...lastPatch(state).options].sort()).toEqual(['keep_me:true', 'localai_maximum_prompts:true', 'localai_maximum_replies:true'])
    // The options of Maximum are never fields of their own.
    await openSwitches(page)
    await expect(field(page, 'options-localai_maximum_prompts-field')).toHaveCount(0)
    await expect(field(page, 'options-localai_maximum_replies-field')).toHaveCount(0)
  })

  test('a file in the older form of Maximum reads as Maximum and keeps its values until another level is picked', async ({ page }) => {
    const legacy = maxOptions('prompts').map(o => `  - ${o}:true\n`).join('')
    const state = await open(page, MODEL, { configs: { [MODEL]: `${CONFIGS[MODEL]}${legacy}` } })
    await ready(page)
    await expect(level(page, 'prompts', 'max')).toHaveAttribute('aria-checked', 'true')
    await expect(level(page, 'replies', 'auto')).toHaveAttribute('aria-checked', 'true')
    await expect(save(page)).toBeDisabled()
    // Another level writes the new form.
    await level(page, 'prompts', 'auto').click()
    await level(page, 'prompts', 'max').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect([...lastPatch(state).options].sort()).toEqual(['keep_me:true', 'localai_maximum_prompts:true'])
  })

  test('the plain upstream link sets every row to Off, and is off once they are', async ({ page }) => {
    const state = await open(page, MODEL, { loaded: loadedModel(GB10_DEFAULTS, { memory_fit: MEMORY_FIT }) })
    await ready(page)
    await expect(page.getByTestId('rt-speed-larger_than_memory-set')).toBeVisible()
    await page.getByTestId('rt-speed-plain').click()
    for (const row of ['prompts', 'replies', 'larger_than_memory']) await expect(level(page, row, 'off')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-speed-plain')).toBeDisabled()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    const written = lastPatch(state).options
    expect(written).toHaveLength(1 + 45 + 45 + 4)
    // The steps for one kind of hardware are not written.
    expect(written).not.toContain('localai_metal_fa_gqa:false')
  })

  test('switches set one by one read as Custom, which changes nothing, and open the fold', async ({ page }) => {
    const state = await open(page, MODEL, { configs: { [MODEL]: `${CONFIGS[MODEL]}  - localai_glue:false\n  - localai_mmq_group:true\n` } })
    await ready(page)
    await expect(level(page, 'prompts', 'custom')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-speed-prompts-line')).toHaveText('Custom: 2 steps are set one by one in Advanced. Pick a level to replace them.')
    await expect(level(page, 'replies', 'auto')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-switches')).toHaveAttribute('open', '')
    await expect(field(page, 'options-localai_glue-false')).toHaveAttribute('aria-checked', 'true')
    await expect(save(page)).toBeDisabled()
    // Picking a level replaces them.
    await level(page, 'prompts', 'auto').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true'])
  })

  test('a switch set by hand in the fold makes its row Custom', async ({ page }) => {
    await open(page)
    await ready(page)
    await openSwitches(page)
    await field(page, 'options-localai_glue-false').click()
    await expect(level(page, 'prompts', 'custom')).toHaveAttribute('aria-checked', 'true')
    await field(page, 'options-localai_glue-').click()
    await expect(level(page, 'prompts', 'auto')).toHaveAttribute('aria-checked', 'true')
  })

  test('each switch says its row, whether it keeps the output exact, its hardware and its default', async ({ page }) => {
    await open(page)
    await ready(page)
    await openSwitches(page)
    for (const [row, title] of [['prompts', 'Faster prompts'], ['replies', 'Faster replies'], ['larger_than_memory', 'Larger than memory'], ['other', 'For one kind of hardware']]) {
      await expect(page.getByTestId(`rt-switches-${row}`)).toContainText(title)
    }
    await expect(page.getByTestId('rt-switches-other').locator('[data-testid$="-field"]')).toHaveCount(otherCount)
    // Exact or changes output, with the measured line.
    await expect(field(page, 'options-localai_pdl_stage-exactness')).toHaveText('Exact output')
    await expect(field(page, 'options-localai_pdl_stage-quality')).toHaveCount(0)
    await expect(field(page, 'options-localai_int8_dense-exactness')).toHaveText('Changes output')
    await expect(field(page, 'options-localai_int8_dense-quality')).toContainText('Mean KL 0.012 to 0.013')
    await expect(field(page, 'options-localai_moe_group_small-quality')).toContainText('No comparison of its output')
    const hardware = {
      localai_mmq_stream_k_order: 'NVIDIA CUDA',
      localai_fa_ncols2: 'NVIDIA CUDA',
      localai_pdl_stage: 'NVIDIA CUDA, Hopper and newer',
      localai_mmq_few_start: 'NVIDIA GB10 and Thor',
      localai_moe_group_small: 'NVIDIA CUDA',
      localai_drop_page_cache: 'Linux, GPU that shares memory with the CPU',
      localai_fast_sample: 'Every backend',
      localai_graph_arenas: 'Every backend',
      localai_split_gate: 'NVIDIA CUDA and AMD ROCm (not RDNA)',
      localai_small_k_inclusive: 'NVIDIA CUDA and AMD ROCm (not RDNA); Automatic: Jetson Thor only',
      localai_mmvq_geom: 'NVIDIA CUDA; Automatic: Jetson Thor only',
      localai_li_small_tile: 'NVIDIA CUDA and AMD ROCm; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_hc_norm: 'NVIDIA CUDA and AMD ROCm, RDNA3.5; Automatic: NVIDIA with shared memory, 11.0 or newer, and RDNA3.5',
      localai_rdna35_q6k_mmq: 'AMD ROCm, RDNA3.5',
      localai_rdna35_fa_wmma_nogqa: 'AMD ROCm, RDNA3.5',
      localai_moe_reduce_order: 'AMD ROCm and NVIDIA CUDA; Automatic: AMD RDNA3.5 with shared memory',
      localai_metal_moe_fewrow: 'Apple Metal',
      localai_metal_fa_gqa: 'Apple Metal',
      localai_moe_stream: 'Any GPU, for mixture-of-experts models that run partly from disk',
      localai_moe_prefetch: 'Any GPU, for mixture-of-experts models that run partly from disk',
      localai_moe_cache_preload: 'Any GPU, for mixture-of-experts models with a MoE cache',
      localai_prompt_sweep: 'Any GPU, for DeepSeek V4.1 models with a MoE cache',
      localai_mmq_fused_iq: 'NVIDIA CUDA, Turing and newer',
      localai_fa_q4_0_rows: 'NVIDIA CUDA',
      localai_ngram_auto: 'Every backend, for models with no draft model and no MTP',
      localai_mtp_lookup: 'Every backend with native MTP',
      localai_mmq_group: 'NVIDIA CUDA',
      localai_gdn_mma: 'NVIDIA CUDA',
      localai_ssm_conv_prefill: 'NVIDIA CUDA, SM80, SM120, SM121 and integrated SM110, or AMD ROCm gfx1151',
      localai_direct_pack: 'One visible CUDA device, GB10 or discrete SM120 with 170 or 188 SMs',
      localai_expert_pf: 'NVIDIA CUDA',
      localai_moe_groups: 'NVIDIA CUDA',
      localai_int8_dense: 'NVIDIA CUDA',
      localai_glue: 'NVIDIA CUDA',
      localai_gdn_ninfer: 'NVIDIA CUDA',
      localai_gdn_heads: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_qkv_conv: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_qkv_conv_replay: 'Where localai_qkv_conv runs',
      localai_gdn_close_split: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_attn_glue: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_verify_ids: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_verify_ids_taps: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_prefill_fusion: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_ext_hc_pre: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_ext_hc_gate_mma: 'NVIDIA CUDA',
      localai_ext_hc_gate_tile: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_ext_moe_fp4: 'NVIDIA CUDA',
      localai_ext_moe_mxfp4: 'NVIDIA CUDA, FP4 tensor cores (compute capability 12.0 and 12.1); Automatic: NVIDIA with shared memory, 12.0 or newer, when the copy fits',
      localai_ext_hc_post: 'NVIDIA CUDA',
      localai_ext_ffn_post: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_int8_dense_wide: 'NVIDIA CUDA',
      localai_int8_dense_band: 'NVIDIA CUDA',
      localai_ext_rows16: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_prompt_chunk: 'GPU',
      localai_prompt_chunk_slots: 'GPU',
      localai_nvfp4_mmvq_geom: 'NVIDIA CUDA',
      localai_ext_moe_few: 'NVIDIA CUDA',
      localai_ext_hc_few: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_ext_gdn: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_gdn_replay: 'Where localai_ext_gdn runs',
      localai_ext_gdp: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_gdn_qkv_bf16: 'NVIDIA CUDA',
      localai_gdn_z_bf16: 'NVIDIA CUDA',
      localai_int8_dense_tma: 'NVIDIA CUDA, compute capability 9.0 or newer; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_int8_dense_early: 'NVIDIA CUDA, compute capability 8.0 or newer',
      localai_top_k_chunk: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer',
      localai_ext_hc_link: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_q1_mmvq: 'NVIDIA CUDA',
      localai_ext_hc_few_pair: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_qsa_pick: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_qsa_score: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_qsa_kv_max: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_q8_few: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_hc_few_tr: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_moe_down: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_moe_half: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_moe_tiles: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer',
      localai_ext_head_screen: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_head_screen_rows: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_ext_head_sketch: 'NVIDIA CUDA and AMD ROCm (32-lane waves)',
      localai_result_batch: 'Every backend',
      localai_yield_park: 'GPU that shares memory with the CPU',
      localai_gpu_sample_temp: 'GPU that shares memory with the CPU',
      localai_gpu_sample_penalty: 'GPU that shares memory with the CPU',
      localai_kpool_reuse: 'Every backend',
      localai_kv_pad: 'Every backend',
      localai_mtp_prompt_lite: 'Every backend; Automatic: NVIDIA or AMD with shared memory, NVIDIA 11.0 or newer',
      localai_fast_logprobs: 'Every backend; Automatic: GPU that shares memory with the CPU',
      localai_mtp_prompt_tail: 'Every backend',
      localai_state_arena: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_mtp_wide: 'Every backend with native MTP',
      localai_mtp_one_stream: 'DGX Spark (GB10) and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file',
      localai_mtp_vocab_paired: 'DGX Spark (GB10), Jetson Thor and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file (GB10 and Jetson Thor also with the head in a separate draft file)',
      localai_mtp_len_tune: 'NVIDIA GPU with its own memory, a model with its MTP head inside the file',
      localai_draft_window_price: 'Any GPU, a model with its MTP head inside the file',
      localai_draft_accept_gate: 'Any GPU, a model with its MTP head inside the file',
      localai_dflash_one_stream: 'Any GPU, a DFlash-family drafter; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_draft_quant: 'Any GPU, a drafter file with full-precision matrices; Automatic: NVIDIA with shared memory, 11.0 or newer',
      localai_prompt_lane: 'Every backend',
      localai_exact_verify: 'NVIDIA CUDA; off by default',
      localai_softcap_relu_sqr: 'NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer',
      localai_mxfp4_gb10: 'NVIDIA GB10',
      localai_mmq_few_dense: 'NVIDIA Thor',
      localai_mmq_few_short: 'NVIDIA GB10 and Thor',
    }
    for (const [option, text] of Object.entries(hardware)) {
      await expect(field(page, `options-${option}-hardware`), option).toHaveText(text)
    }
    await expect(field(page, 'options-localai_pdl_stage-')).toHaveText('Default (On)')
    await expect(field(page, 'options-localai_mtp_lookup-')).toHaveText('Default (On)')
    for (const option of ['localai_mmq_group', 'localai_gdn_mma', 'localai_mmq_stream_k_order', 'localai_fa_ncols2', 'localai_moe_group_small', 'localai_split_gate', 'localai_mmvq_geom']) {
      await expect(field(page, `options-${option}-`), option).toHaveText('Default (Auto)')
    }
    await expect(field(page, 'options-localai_split_gate-field')).toContainText('No effect any more')
    await expect(field(page, 'options-localai_moe_group_small-field')).toContainText('MXFP4')
    // The variable shows with the other technical names.
    await expect(field(page, 'options-localai_metal_moe_fewrow-env')).toBeHidden()
    await page.getByTestId('rt-flags-toggle').click()
    await expect(field(page, 'options-localai_metal_moe_fewrow-option')).toHaveText('localai_metal_moe_fewrow')
    await expect(field(page, 'options-localai_metal_moe_fewrow-env')).toHaveText('LLAMA_LOCALAI_METAL_MOE_FEWROW')
  })

  test('a switch writes its option, and On writes true', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await openSwitches(page)
    await field(page, 'options-localai_metal_moe_fewrow-false').click()
    await field(page, 'options-localai_moe_group_small-true').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true', 'localai_metal_moe_fewrow:false', 'localai_moe_group_small:true'])
  })

  test('a switch shows plain words and keeps the technical ones behind More', async ({ page }) => {
    await open(page)
    await ready(page)
    await openSwitches(page)
    const hint = page.locator('#rt-options-localai_pdl_stage-hint')
    await expect(hint).toContainText('Replies are written faster, with identical results.')
    await expect(hint.getByText('mat-vec kernel')).toBeHidden()
    await hint.getByText('More').click()
    await expect(hint.getByText('mat-vec kernel')).toBeVisible()
  })

  test('the rows fit a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await open(page, MODEL, { loaded: loadedModel(GB10_DEFAULTS, { memory_fit: MEMORY_FIT }) })
    await ready(page)
    await openSwitches(page)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0)
  })
})

test.describe('Runtime tuning: what the loaded model detected', () => {
  const label = (page, option) => field(page, `options-localai_${option}-`)
  const stepsOn = (page, row) => page.getByTestId(`rt-speed-${row}-line`)

  test('each detected GPU reports every patch switch exactly once', () => {
    // The options of Maximum are no switches: the report lists the switches they turn on.
    const maxKeys = SCHEMA.speed_rows.map(r => r.max_key).filter(Boolean)
    const options = SCHEMA.flags.filter(flag => flag.group === 'localai_patches' && !maxKeys.includes(flag.key)).map(flag => flag.option).sort()
    for (const report of [GB10_DEFAULTS, DISCRETE_DEFAULTS, NVIDIA_DEFAULTS, THOR_DEFAULTS]) {
      expect(report.switches.map(s => s.option).sort(), report.devices[0].name).toEqual(options)
    }
  })

  test('a GB10 says what Automatic does for each row, and the row for disk models appears with a streaming model', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(GB10_DEFAULTS) })
    await ready(page)
    await expect(page.getByTestId('rt-detected')).toHaveText('Detected: NVIDIA GB10, shared memory (sm_121)')
    await expect(page.getByTestId('rt-not-loaded')).toHaveCount(0)
    // The steps that are on for this GPU: the report says 10 of the prompts row and 9 of the replies row.
    const on = (row) => rowOptions(row).filter(o => GB10_DEFAULTS.switches.find(s => s.option === o)?.state === 'on').length
    await expect(stepsOn(page, 'prompts')).toContainText(`Automatic: ${on('prompts')} steps on for this hardware.`)
    await expect(stepsOn(page, 'replies')).toContainText(`Automatic: ${on('replies')} steps on for this hardware.`)
    // Some of the steps that are on change the output slightly, and the line says so.
    await expect(stepsOn(page, 'prompts')).toContainText('Some change the output slightly.')
    await expect(page.getByTestId('rt-speed-larger_than_memory')).toHaveCount(0)
  })

  test('on Maximum the line says how many of its steps apply on the loaded device', async ({ page }) => {
    const config = `${CONFIGS[MODEL]}  - localai_maximum_prompts:true\n  - localai_maximum_replies:true\n`
    await open(page, MODEL, { configs: { [MODEL]: config }, loaded: loadedModel(withMaximum(GB10_DEFAULTS, ['prompts', 'replies'])) })
    await ready(page)
    await expect(level(page, 'prompts', 'max')).toHaveAttribute('aria-checked', 'true')
    const all = (row) => maxOptions(row).length
    await expect(stepsOn(page, 'prompts')).toContainText(`Maximum: ${all('prompts')} of ${all('prompts')} steps apply on this device.`)
    await expect(stepsOn(page, 'prompts')).toContainText('Output differs slightly')
    await expect(stepsOn(page, 'replies')).toContainText(`Maximum: ${all('replies')} of ${all('replies')} steps apply on this device.`)
    // A switch the Maximum level turned on says so in the fold.
    await openSwitches(page)
    await expect(label(page, 'int8_dense')).toHaveText('Maximum: on for this hardware')
  })

  test('on Maximum a device of no measured class gets none of its steps', async ({ page }) => {
    const config = `${CONFIGS[MODEL]}  - localai_maximum_prompts:true\n`
    await open(page, MODEL, { configs: { [MODEL]: config }, loaded: loadedModel(DISCRETE_DEFAULTS) })
    await ready(page)
    await expect(level(page, 'prompts', 'max')).toHaveAttribute('aria-checked', 'true')
    await expect(stepsOn(page, 'prompts')).toHaveText(`Maximum: 0 of ${maxOptions('prompts').length} steps apply on this device.`)
  })

  test('a model that streams from disk gets the larger than memory row', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(GB10_DEFAULTS, { memory_fit: MEMORY_FIT }) })
    await ready(page)
    await expect(page.getByTestId('rt-speed-larger_than_memory-set')).toContainText('Larger than memory')
    await expect(level(page, 'larger_than_memory', 'max')).toHaveCount(0)
    await expect(stepsOn(page, 'larger_than_memory')).toHaveText('Automatic: 4 steps on for this hardware.')
  })

  test('a card keeps the prompts row for the longer prompt chunk, the one step that is not tied to a vendor', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(DISCRETE_DEFAULTS) })
    await ready(page)
    await expect(page.getByTestId('rt-detected')).toHaveText('Detected: AMD Radeon RX 7900 XTX, separate GPU memory (gfx1100)')
    await expect(page.getByTestId('rt-speed-prompts')).toHaveCount(1)
    await expect(page.getByTestId('rt-speed-replies-set')).toBeVisible()
    await openSwitches(page)
    // Every switch is still in the fold, with what Automatic does here.
    await expect(label(page, 'mtp_lookup')).toHaveText('Automatic: on for this GPU')
    await expect(label(page, 'moe_group_small')).toHaveText('Automatic: off for this GPU')
    await expect(label(page, 'mmq_group')).toHaveText('Automatic: not used here')
  })

  test('an NVIDIA card shows the GB10-only steps as off by Automatic', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(NVIDIA_DEFAULTS) })
    await ready(page)
    await openSwitches(page)
    for (const option of ['mtp_lookup', 'gdn_mma', 'split_gate']) await expect(label(page, option)).toHaveText('Automatic: on for this GPU')
    for (const option of ['mmq_group', 'mmq_stream_k_order', 'fa_ncols2']) await expect(label(page, option)).toHaveText('Automatic: off for this GPU')
    await expect(label(page, 'direct_pack')).toHaveText('Automatic: not used here')
  })

  for (const name of ['NVIDIA GeForce RTX 5090', 'NVIDIA RTX PRO 6000 Blackwell Server Edition']) {
    test(`${name} reports direct packing and accepts the model opt-out`, async ({ page }) => {
      const report = {
        devices: [{ name, backend: 'CUDA', memory: 'separate', generation: 'sm_120' }],
        switches: [sw('direct_pack', 'on')],
      }
      const state = await open(page, MODEL, { loaded: loadedModel(report) })
      await ready(page)
      await openSwitches(page)
      await expect(label(page, 'direct_pack')).toHaveText('Automatic: on for this GPU')
      await field(page, 'options-localai_direct_pack-false').click()
      await save(page).click()
      await expect.poll(() => state.patches.length).toBe(1)
      expect(lastPatch(state).options).toContain('localai_direct_pack:false')
    })
  }

  test('a Jetson Thor runs the short-row switches on Automatic', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(THOR_DEFAULTS) })
    await ready(page)
    await openSwitches(page)
    for (const option of ['mtp_lookup', 'mmq_group', 'gdn_mma', 'ssm_conv_prefill', 'split_gate', 'small_k_inclusive', 'mmvq_geom', 'li_small_tile', 'hc_norm']) {
      await expect(label(page, option)).toHaveText('Automatic: on for this GPU')
    }
    await expect(label(page, 'direct_pack')).toHaveText('Automatic: not used here')
  })

  test('a memory-mapped model says why the page cache switch is not used', async ({ page }) => {
    const defaults = { ...GB10_DEFAULTS, switches: [...GB10_DEFAULTS.switches.filter(s => s.option !== 'localai_drop_page_cache'), sw('drop_page_cache', 'not_used', 'default', 'mmap')] }
    await open(page, MODEL, { loaded: loadedModel(defaults) })
    await ready(page)
    await openSwitches(page)
    await expect(label(page, 'drop_page_cache')).toHaveText('Automatic: not used with mmap')
    await expect(field(page, 'options-localai_drop_page_cache-mmap'))
      .toHaveText('Not used because the model file is memory-mapped (mmap). It frees memory only when the model is read into memory.')
  })

  test('after a save the report is read until the reloaded model says something new, then no more', async ({ page }) => {
    const state = await open(page, MODEL, { loaded: loadedModel(GB10_DEFAULTS) })
    await ready(page)
    await expect(page.getByTestId('rt-detected')).toBeVisible()
    const before = state.reads
    await openSwitches(page)
    await field(page, 'options-localai_fast_sample-false').click()
    // The server unloads the model on a configuration change.
    state.loaded = []
    await save(page).click()
    await expect(page.getByTestId('rt-not-loaded')).toBeVisible()
    state.loaded = loadedModel(NVIDIA_DEFAULTS)
    await expect(page.getByTestId('rt-detected')).toContainText('RTX 4090', { timeout: 10_000 })
    const after = state.reads
    expect(after).toBeGreaterThan(before)
    await page.waitForTimeout(4500)
    expect(state.reads).toBe(after)
  })

  test('a set switch is an override with one click back to Automatic', async ({ page }) => {
    const state = await open(page, MODEL, {
      configs: { [MODEL]: `${CONFIGS[MODEL]}  - localai_fast_sample:false\n` },
      loaded: loadedModel({ ...GB10_DEFAULTS, switches: [...GB10_DEFAULTS.switches.filter(s => s.option !== 'localai_fast_sample'), sw('fast_sample', 'off', 'model')] }),
    })
    await ready(page)
    // A model with a switch of its own opens with the switches in view, and its row reads Custom.
    await expect(page.getByTestId('rt-switches')).toHaveAttribute('open', '')
    await expect(level(page, 'replies', 'custom')).toHaveAttribute('aria-checked', 'true')
    await expect(field(page, 'options-localai_fast_sample-override')).toContainText('Set to Off for this model.')
    await expect(label(page, 'fast_sample')).toHaveText('Automatic')
    await field(page, 'options-localai_fast_sample-automatic').click()
    await expect(field(page, 'options-localai_fast_sample-override')).toHaveCount(0)
    await expect(label(page, 'fast_sample')).toHaveAttribute('aria-checked', 'true')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true'])
  })

  test('a switch the server environment sets is locked and says so', async ({ page }) => {
    await open(page, MODEL, {
      loaded: loadedModel({ ...GB10_DEFAULTS, switches: [...GB10_DEFAULTS.switches.filter(s => s.option !== 'localai_graph_arenas'), sw('graph_arenas', 'off', 'environment')] }),
    })
    await ready(page)
    await expect(page.getByTestId('rt-switches')).toHaveAttribute('open', '')
    await expect(field(page, 'options-localai_graph_arenas-environment'))
      .toHaveText('Fixed to Off by the server environment (LLAMA_LOCALAI_GRAPH_ARENAS). The model setting has no effect.')
    await expect(field(page, 'options-localai_graph_arenas-true')).toBeDisabled()
  })

  test('a loaded model that reports nothing keeps the words of the schema', async ({ page }) => {
    await open(page, MODEL, { loaded: loadedModel(null) })
    await ready(page)
    await openSwitches(page)
    await expect(label(page, 'pdl_stage')).toHaveText('Default (On)')
    await expect(page.getByTestId('rt-speed-prompts-line')).toContainText(`up to ${rowSteps('prompts')} steps`)
    await expect(page.getByTestId('rt-detected')).toHaveCount(0)
  })
})

test.describe('Runtime tuning: draft length', () => {
  const mtp = (...options) => ({
    [MODEL]: `name: moe-lab\nbackend: llama-cpp\nparameters:\n  model: moe.gguf\noptions:\n${['spec_type:draft-mtp', ...options].map(o => `  - ${o}\n`).join('')}`,
  })
  const choice = (page, id) => page.getByTestId(`rt-draft-length-${id}`)
  const about = page => page.getByTestId('rt-draft-length-about')
  const loaded = (drafting = MTP_DRAFTING) => loadedModel({ ...GB10_DEFAULTS, drafting })

  test('Automatic shows how far the loaded model drafts', async ({ page }) => {
    await open(page, MODEL, { configs: mtp(), loaded: loaded() })
    await expect(choice(page, 'auto')).toHaveAttribute('aria-checked', 'true')
    await expect(choice(page, 'auto')).toHaveText('Automatic: up to 6 tokens')
    await expect(about(page)).toHaveText('Automatic: llama.cpp drafts up to 6 tokens when drafting is faster for the current load, and decodes without the drafter otherwise.')
    await expect(page.getByTestId('rt-draft-length-override')).toHaveCount(0)
    await expect(page.getByTestId('rt-draft-length-not-loaded')).toHaveCount(0)
    // The longest draft is Automatic's to pick, not llama.cpp's default of 3.
    await expect(field(page, 'options-spec_n_max')).toHaveAttribute('placeholder', 'Default (6)')
    // Automatic pauses no drafter by default; the model reports the value, and the hint says how to set one.
    await expect(field(page, 'options-spec_max_streams')).toHaveAttribute('placeholder', 'Default (0)')
    await expect(page.getByTestId('rt-drafting').getByRole('textbox', { name: 'Acceptance threshold' })).toHaveAttribute('placeholder', 'Default (0.75)')
    await expect(page.getByTestId('rt-drafting')).toContainText('To pause drafting above a number of requests')
  })

  test('the stream pause shows the rule before the model loads, and the Fixed default on Fixed', async ({ page }) => {
    await open(page, MODEL, { configs: mtp() })
    await expect(field(page, 'options-spec_max_streams')).toHaveAttribute('placeholder', 'Default (0)')
    await choice(page, 'fixed').click()
    // Adaptive and Fixed pause above 4 streams.
    await expect(field(page, 'options-spec_max_streams')).toHaveAttribute('placeholder', 'Default (4)')
    await expect(page.getByTestId('rt-drafting')).not.toContainText('to let more requests draft')
  })

  test('a spec_max_streams the user sets is written as an option', async ({ page }) => {
    const state = await open(page, MODEL, { configs: mtp(), loaded: loaded() })
    await field(page, 'options-spec_max_streams').fill('2')
    await field(page, 'options-spec_max_streams').blur()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBeGreaterThan(0)
    expect(lastPatch(state).options).toEqual(['spec_type:draft-mtp', 'spec_max_streams:2'])
  })

  test('before the model loads it asks for a load', async ({ page }) => {
    await open(page, MODEL, { configs: mtp() })
    await expect(choice(page, 'auto')).toHaveText('Automatic')
    await expect(page.getByTestId('rt-draft-length-not-loaded')).toHaveText('Load the model to see what Automatic does.')
    await expect(field(page, 'options-spec_n_max')).toHaveAttribute('placeholder', 'Default')
  })

  test('a set spec_mode goes back to Automatic and leaves no spec_mode', async ({ page }) => {
    const state = await open(page, MODEL, {
      configs: mtp('spec_mode:fixed'),
      loaded: loaded({ ...MTP_DRAFTING, mode: 'fixed', set_by: 'model' }),
    })
    await expect(choice(page, 'fixed')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-draft-length-override')).toContainText('Set to Fixed for this model.')
    await page.getByTestId('rt-draft-length-automatic').click()
    await expect(choice(page, 'auto')).toHaveAttribute('aria-checked', 'true')
    // The report still tells of the old setting, so it is not repeated.
    await expect(choice(page, 'auto')).toHaveText('Automatic')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBeGreaterThan(0)
    expect(lastPatch(state).options).toEqual(['spec_type:draft-mtp'])
  })

  test('an older spec_adaptive:true reads as Adaptive and is replaced on a change', async ({ page }) => {
    const state = await open(page, MODEL, { configs: mtp('spec_adaptive:true') })
    await expect(choice(page, 'adaptive')).toHaveAttribute('aria-checked', 'true')
    await choice(page, 'fixed').click()
    await save(page).click()
    await expect.poll(() => state.patches.length).toBeGreaterThan(0)
    expect(lastPatch(state).options).toEqual(['spec_type:draft-mtp', 'spec_mode:fixed'])
  })

  test('Off has no draft length and removes both options', async ({ page }) => {
    const state = await open(page, MODEL, { configs: mtp('spec_mode:adaptive', 'spec_adaptive:true') })
    await expect(choice(page, 'adaptive')).toHaveAttribute('aria-checked', 'true')
    await page.getByTestId('rt-draft-mode-off').click()
    await expect(page.getByTestId('rt-draft-length')).toHaveCount(0)
    await save(page).click()
    await expect.poll(() => state.patches.length).toBeGreaterThan(0)
    expect(lastPatch(state).options ?? []).not.toEqual(expect.arrayContaining([expect.stringMatching(/^spec_(mode|adaptive)/)]))
  })

  test('spec_mode:off reads as the Off mode', async ({ page }) => {
    await open(page, MODEL, { configs: mtp('spec_mode:off') })
    await expect(page.getByTestId('rt-draft-mode-off')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-draft-length')).toHaveCount(0)
  })

  test('the choice fits a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await open(page, MODEL, { configs: mtp(), loaded: loaded() })
    await expect(choice(page, 'auto')).toHaveText('Automatic: up to 6 tokens')
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  })
})

test.describe('Runtime tuning: tensor placement', () => {
  test('it is off by default and writes nothing', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('off')
    await expect(page.getByTestId('rt-ot-none')).toBeVisible()
    await field(page, 'threads').fill('4')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(JSON.stringify(lastPatch(state))).not.toContain('-ot')
    expect(state.placements).toEqual([])
  })

  test('MoE experts on CPU asks the server and shows the pattern', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-ot-mode').selectOption('experts')
    await expect(page.getByTestId('rt-ot-regex')).toHaveText(ALL_EXPERTS.slice(4))
    expect(state.placements[0]).toEqual({ placement: { mode: 'experts_cpu_all' } })
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true', ALL_EXPERTS])
  })

  test('the layer-range picker builds the -ot regex', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-ot-mode').selectOption('ranges')
    await page.getByTestId('rt-ot-to-0').fill('6')
    await page.getByTestId('rt-ot-add').click()
    await page.getByTestId('rt-ot-from-1').fill('18')
    await page.getByTestId('rt-ot-to-1').fill('23')
    await expect(page.getByTestId('rt-ot-regex')).toHaveText(INKLING_OT.slice(4))
    expect(state.placements[state.placements.length - 1]).toEqual({
      placement: { mode: 'experts_cpu_layers', layers: [{ from: 0, to: 6 }, { from: 18, to: 23 }] },
    })
    await page.getByTestId('rt-ot-to-1').fill('')
    await expect(page.getByTestId('rt-ot-error')).toContainText('Each range needs a start and an end layer')
    await expect(save(page)).toBeDisabled()
    await page.getByTestId('rt-ot-to-1').fill('23')
    await expect(save(page)).toBeEnabled()
    await page.getByTestId('rt-ot-remove-1').click()
    await expect(page.getByTestId('rt-ot-regex')).toContainText('blk')
  })

  test('first N layers on the GPU sends the counts and shows a server error', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-ot-mode').selectOption('rest')
    await page.getByTestId('rt-ot-gpu-layers').fill('12')
    await page.getByTestId('rt-ot-total-layers').fill('48')
    await expect.poll(() => state.placements[state.placements.length - 1]).toEqual({
      placement: { mode: 'first_layers_gpu', first_gpu_layers: 12, total_layers: 48 },
    })
    await page.getByTestId('rt-ot-gpu-layers').fill('5000')
    await expect(page.getByTestId('rt-ot-error')).toContainText('first_gpu_layers must be between 0 and 999')
  })

  test('a raw regex is checked and written as typed', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-ot-mode').selectOption('raw')
    await page.getByTestId('rt-ot-raw').fill('blk\\.(=CPU')
    await expect(page.getByTestId('rt-ot-error')).toContainText('not a valid regular expression')
    await page.getByTestId('rt-ot-raw').fill('token_embd=CUDA0')
    await expect(page.getByTestId('rt-ot-regex')).toHaveText('token_embd=CUDA0')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toContain('-ot:token_embd=CUDA0')
  })

  test('an entry in the file is read back into the picker', async ({ page }) => {
    await open(page, 'moe-ot')
    await ready(page)
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('ranges')
    await expect(page.getByTestId('rt-ot-from-0')).toHaveValue('0')
    await expect(page.getByTestId('rt-ot-to-0')).toHaveValue('6')
    await expect(page.getByTestId('rt-ot-from-1')).toHaveValue('18')
    await expect(page.getByTestId('rt-ot-to-1')).toHaveValue('23')
    // The placement entries are not raw options.
    await expect(page.getByTestId('rt-raw-empty')).toBeVisible()
  })
})

test.describe('Runtime tuning: presets', () => {
  test('a preset fills fields, lists the changes, stays editable and undoes', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-preset-bigMoe').click()
    const applied = page.getByTestId('rt-applied')
    await expect(applied).toContainText('Big MoE on a small GPU')
    await expect(page.getByTestId('rt-change-flash_attention')).toContainText('Default')
    await expect(page.getByTestId('rt-change-flash_attention')).toContainText('On')
    await expect(page.getByTestId('rt-change-cache_type_k')).toContainText('q8_0')
    await expect(page.getByTestId('rt-change-options--ot')).toContainText(ALL_EXPERTS)
    await expect(field(page, 'flash_attention-on')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('experts')
    // Still editable after the preset.
    await field(page, 'cache_type_k').selectOption('f16')
    await page.getByTestId('rt-undo').click()
    await expect(applied).toHaveCount(0)
    await expect(field(page, 'flash_attention-')).toHaveAttribute('aria-checked', 'true')
    // The edit made after the preset is kept.
    await expect(field(page, 'cache_type_k')).toHaveValue('f16')
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('off')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state)).toMatchObject({ cache_type_k: 'f16' })
    expect(lastPatch(state)).not.toHaveProperty('flash_attention')
  })

  test('the other presets fill their settings', async ({ page }) => {
    await open(page)
    await ready(page)
    await page.getByTestId('rt-preset-maxContext').click()
    await expect(field(page, 'context_size')).toHaveValue('131072')
    await page.getByTestId('rt-preset-lowVram').click()
    await expect(field(page, 'context_size')).toHaveValue('4096')
    await expect(field(page, 'cache_type_v')).toHaveValue('q4_0')
    await expect(field(page, 'options-ubatch')).toHaveValue('128')
    // Upstream llama.cpp is a choice of the patches profile, not a preset button.
    await expect(page.getByTestId('rt-preset-upstream')).toHaveCount(0)
  })
})

test.describe('Runtime tuning: command preview', () => {
  test('the preview follows the form and copies', async ({ page, context }) => {
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    const state = await open(page)
    await ready(page)
    const cmd = page.getByTestId('rt-preview-command')
    await expect(cmd).toHaveText('llama-server -m moe-lab-Q4_K_M.gguf --ctx-size 8192')
    await field(page, 'threads').fill('6')
    await expect(cmd).toHaveText('llama-server -m moe-lab-Q4_K_M.gguf --ctx-size 8192 -t 6')
    // Typing is debounced: one request for the whole word.
    const before = state.previews.length
    await field(page, 'context_size').click()
    await page.keyboard.press('End')
    await page.keyboard.type('00', { delay: 30 })
    await expect(cmd).toContainText('--ctx-size 819200')
    expect(state.previews.length - before).toBe(1)
    expect(state.previews[state.previews.length - 1]).toMatchObject({ context_size: 819200, threads: 6, options: ['keep_me:true'] })
    await page.getByTestId('rt-preview-copy').click()
    await expect(page.getByTestId('rt-preview-copy')).toHaveText('Copied')
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('--ctx-size 819200 -t 6')
  })

  test('a preview error is shown in place', async ({ page }) => {
    await open(page, MODEL, { preview: 'error' })
    await ready(page)
    await expect(page.getByTestId('rt-preview-error')).toContainText('preview failed')
    await expect(page.getByTestId('rt-preview-copy')).toBeDisabled()
  })
})

test.describe('Runtime tuning: paste a command', () => {
  test('the Inkling command fills every field and leaves nothing unmapped', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-paste-text').fill(INKLING_COMMAND)
    await page.getByTestId('rt-paste-fill').click()
    await expect(page.getByTestId('rt-paste-filled')).toContainText('Every flag was mapped.')
    await expect(page.getByTestId('rt-paste-unmapped')).toHaveCount(0)
    await expect(page.getByTestId('rt-paste-warnings')).toHaveCount(0)
    expect(state.parses).toEqual([INKLING_COMMAND])

    const values = {
      context_size: '18000', gpu_layers: '99', 'options-parallel': '1', 'options-ubatch': '64',
      threads: '6', 'options-threads_batch': '12', 'parameters-temperature': '1', 'parameters-top_k': '0',
    }
    for (const [id, v] of Object.entries(values)) await expect(field(page, id), id).toHaveValue(v)
    await expect(page.locator('#rt-parameters-top_p')).toHaveValue('1')
    await expect(page.locator('#rt-parameters-min_p')).toHaveValue('0')
    await expect(field(page, 'cache_type_k')).toHaveValue('q8_0')
    await expect(field(page, 'cache_type_v')).toHaveValue('q8_0')
    for (const id of ['flash_attention-on', 'options-fit-off', 'options-no_op_offload-true', 'options-use_jinja-true']) {
      await expect(field(page, id), id).toHaveAttribute('aria-checked', 'true')
    }
    await expect(page.getByTestId('rt-load-mode')).toHaveValue('none')
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('ranges')
    await expect(page.getByTestId('rt-ot-regex')).toHaveText(INKLING_OT.slice(4))
    // Nothing from the command lands in the raw options.
    await expect(page.getByTestId('rt-raw-0')).toHaveValue('keep_me:true')
    await expect(page.getByTestId('rt-raw-1')).toHaveCount(0)

    // The model file of the command is offered, not written.
    await expect(page.getByTestId('rt-paste-model-file')).toContainText('Inkling-2-Mini-UD-Q3_K_XL.gguf')
    await expect(page.getByTestId('rt-applied')).toContainText('Pasted command')

    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    const patch = lastPatch(state)
    expect(patch).toMatchObject({
      context_size: 18000, threads: 6, gpu_layers: 99, flash_attention: 'on', cache_type_k: 'q8_0', cache_type_v: 'q8_0', mmap: false,
      parameters: { model: 'moe-lab-Q4_K_M.gguf', temperature: 1, top_p: 1, top_k: 0, min_p: 0 },
    })
    expect(patch.options).toEqual(['keep_me:true', 'use_jinja:true', 'parallel:1', 'ubatch:64', 'threads_batch:12', 'fit:off', 'no_op_offload', INKLING_OT])
  })

  test('the model file of a command is used only when chosen', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-paste-text').fill(INKLING_COMMAND)
    await page.getByTestId('rt-paste-fill').click()
    await page.getByTestId('rt-paste-use-model').click()
    await expect(page.getByTestId('rt-paste-model-file')).toHaveCount(0)
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).parameters.model).toBe('Inkling-2-Mini-UD-Q3_K_XL.gguf')
  })

  test('flags it cannot map are listed with reasons and can be kept or dropped', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByTestId('rt-paste-text').fill(MIXED_COMMAND)
    await page.getByTestId('rt-paste-fill').click()
    const list = page.getByTestId('rt-paste-unmapped')
    await expect(list).toContainText('Flags not mapped: 5')
    await expect(page.getByTestId('rt-unmapped-0')).toContainText('--host 0.0.0.0')
    await expect(page.getByTestId('rt-unmapped-0')).toContainText('ignored: LocalAI starts')
    await expect(page.getByTestId('rt-unmapped-ignored-0')).toHaveText('Ignored')
    await expect(page.getByTestId('rt-unmapped-keep-0')).toHaveCount(0)
    // Kept by the server as raw options.
    await expect(page.getByTestId('rt-unmapped-2')).toContainText('Kept')
    await expect(page.getByTestId('rt-raw-1')).toHaveValue('--rope-freq-base:10000')
    await expect(page.getByTestId('rt-raw-2')).toHaveValue('--no-perf')
    // A bad value is offered to keep, in one click.
    await expect(page.getByTestId('rt-unmapped-4')).toContainText('"abc" is not an integer')
    await page.getByTestId('rt-unmapped-keep-4').click()
    await expect(page.getByTestId('rt-unmapped-4')).toContainText('Kept')
    await expect(page.getByTestId('rt-raw-3')).toHaveValue('-t:abc')
    // And a kept one can be dropped.
    await page.getByTestId('rt-unmapped-drop-3').click()
    await expect(page.getByTestId('rt-raw-2')).toHaveValue('-t:abc')
    await expect(page.getByTestId('rt-paste-warnings')).toContainText('is a path')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['keep_me:true', '--rope-freq-base:10000', '-t:abc'])
  })

  test('a command the server cannot read says why', async ({ page }) => {
    await open(page)
    await ready(page)
    await page.getByTestId('rt-paste-text').fill('llama-server -m "unclosed "')
    await page.getByTestId('rt-paste-fill').click()
    await expect(page.getByTestId('rt-paste-error')).toContainText('unclosed quote in the command')
  })
})

test.describe('Runtime tuning: advanced options', () => {
  test('raw entries can be added, edited and removed, but not a field twice', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await expect(page.getByTestId('rt-raw-0')).toHaveValue('keep_me:true')
    await page.getByTestId('rt-raw-add').click()
    await page.getByTestId('rt-raw-1').fill('ubatch:32')
    await expect(page.getByTestId('rt-raw-error-1')).toContainText('ubatch is set by a field above')
    await expect(save(page)).toBeDisabled()
    await page.getByTestId('rt-raw-1').fill('--rope-freq-base:10000')
    await page.getByTestId('rt-raw-0').fill('keep_me:false')
    await page.getByTestId('rt-raw-remove-0').click()
    await expect(page.getByTestId('rt-raw-0')).toHaveValue('--rope-freq-base:10000')
    await save(page).click()
    await expect.poll(() => state.patches.length).toBe(1)
    expect(lastPatch(state).options).toEqual(['--rope-freq-base:10000'])
  })
})

test.describe('Runtime tuning: the YAML tab', () => {
  test('a YAML save shows in the form', async ({ page }) => {
    const state = await open(page)
    await ready(page)
    await page.getByRole('button', { name: 'YAML' }).click()
    const editor = page.locator('.cm-content')
    await editor.click()
    await page.keyboard.press('ControlOrMeta+a')
    await page.keyboard.press('Delete')
    await page.keyboard.insertText('name: moe-lab\nbackend: llama-cpp\nparameters:\n  model: moe-lab-Q4_K_M.gguf\n  temperature: 0.4\ncontext_size: 16384\nflash_attention: "off"\noptions:\n  - ubatch:256\n  - \'-ot:\\.ffn_.*_exps.*=CPU\'\n')
    await save(page).click()
    await expect.poll(() => state.edits.length).toBe(1)
    await page.getByRole('button', { name: 'Interactive' }).click()
    await expect(field(page, 'context_size')).toHaveValue('16384')
    await expect(field(page, 'options-ubatch')).toHaveValue('256')
    await expect(field(page, 'parameters-temperature')).toHaveValue('0.4')
    await expect(field(page, 'flash_attention-off')).toHaveAttribute('aria-checked', 'true')
    await expect(page.getByTestId('rt-ot-mode')).toHaveValue('experts')
  })
})

test.describe('Runtime tuning: phone', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('the section stacks and the preview sits under the form', async ({ page }) => {
    await open(page)
    await ready(page)
    const form = await page.getByTestId('rt-group-memory').boundingBox()
    const preview = await page.getByTestId('rt-preview').boundingBox()
    expect(preview.y).toBeGreaterThan(form.y)
    const width = await page.evaluate(() => document.documentElement.scrollWidth)
    expect(width).toBeLessThanOrEqual(390)
  })
})
