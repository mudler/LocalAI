import { test, expect } from './coverage-fixtures.js'
import { METADATA, MODEL, mockRuntime } from './engine-runtime-fixtures.js'

// The frame of the model editor: where the section rail sits, how wide the
// page is and whether the command preview of Runtime tuning is beside the
// form. Italian, because its labels are long enough to show a clipped control.

const SECTIONS = {
  sections: [...METADATA.sections, { id: 'templates', label: 'Templates', icon: 'file-text', order: 20 }],
  fields: [...METADATA.fields, {
    path: 'template.chat', yaml_key: 'chat', go_type: 'string', ui_type: 'string', section: 'templates',
    label: 'Chat template', description: 'Template of a chat', component: 'input', order: 0,
  }],
}

async function open(page, width, height) {
  await page.setViewportSize({ width, height })
  await page.addInitScript(() => localStorage.setItem('localai-language', 'it'))
  await mockRuntime(page, { configs: { [MODEL]: `name: ${MODEL}\nbackend: llama-cpp\ncontext_size: 8192\ntemplate:\n  chat: x\n` } })
  await page.route('**/api/models/config-metadata*', route => route.fulfill({ json: SECTIONS }))
  await page.goto(`/app/model-editor/${MODEL}`)
  await expect(page.getByTestId('rt-quick')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('.set-rail__item')).toHaveCount(3)
}

const box = locator => locator.boundingBox()

// The rail is a row when its items share one line.
const railIsRow = page => page.locator('.set-rail__item').evaluateAll(
  els => new Set(els.map(el => Math.round(el.getBoundingClientRect().top))).size === 1)

// Nothing scrolls sideways, and no choice leaves the section.
async function expectNoClipping(page) {
  const bad = await page.evaluate(() => {
    const out = []
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth) out.push('page scrolls sideways')
    const rt = document.querySelector('.rt').getBoundingClientRect()
    for (const el of document.querySelectorAll('.rt .ui-seg, .rt .ui-seg button, .rt .dk-label, .rt-quick__title')) {
      const b = el.getBoundingClientRect()
      if (!b.width) continue
      if (b.right > rt.right + 1 || el.scrollWidth > el.clientWidth + 1) out.push(el.textContent.trim())
    }
    return out
  })
  expect(bad).toEqual([])
}

async function expectSideColumn(page) {
  const main = await box(page.locator('.rt__main'))
  const aside = await box(page.locator('.rt__aside'))
  expect(aside.x).toBeGreaterThanOrEqual(main.x + main.width)
}

test.describe('Model editor layout', () => {
  test('at the launcher window size the rail is a top row and the command preview is beside the form', async ({ page }) => {
    await open(page, 1100, 720)
    expect(await railIsRow(page)).toBe(true)
    await expectSideColumn(page)
    await expectNoClipping(page)

    // Scrolled, the row stays and the side column stays under it.
    await page.locator('.rt__main > *').nth(2).evaluate(el => el.scrollIntoView())
    const rail = await box(page.locator('.set-rail'))
    expect(rail.y).toBeGreaterThanOrEqual(0)
    expect((await box(page.locator('.rt__aside'))).y).toBeGreaterThanOrEqual(rail.y + rail.height)

    // A jump to a section leaves its heading under the row, not behind it.
    await page.locator('.set-rail__item', { hasText: 'Templates' }).click()
    const heading = page.locator('.me-section-head', { hasText: 'Templates' })
    await expect.poll(async () => {
      const r = await box(page.locator('.set-rail'))
      return (await box(heading)).y - (r.y + r.height)
    }).toBeGreaterThanOrEqual(0)
  })

  test('a wide screen keeps the rail at the side and uses more than the medium width', async ({ page }) => {
    await open(page, 1728, 1000)
    expect(await railIsRow(page)).toBe(false)
    expect((await box(page.locator('.me-head'))).width).toBeGreaterThan(1080)
    await expectSideColumn(page)
    await expectNoClipping(page)
  })

  test('a narrow window keeps one column', async ({ page }) => {
    await open(page, 720, 720)
    expect(await railIsRow(page)).toBe(true)
    const main = await box(page.locator('.rt__main'))
    expect((await box(page.locator('.rt__aside'))).y).toBeGreaterThanOrEqual(main.y + main.height)
    await expectNoClipping(page)
  })
})
