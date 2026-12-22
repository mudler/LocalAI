import { test, expect } from './coverage-fixtures.js'
import { MEMBER, app, sessionFor, mockAddons } from './addons-fixtures.js'

// sdk.layers: the dialog the host draws for an add-on page takes the width the
// add-on asks for.

const base = `/api/addons/layers/assets/${'e'.repeat(64)}`

const MODULE = `export function createAddon(sdk) {
  const h = sdk.React.createElement
  const open = (wide) => sdk.layers.openDialog({ title: 'Details', wide, render: () => h('p', null, 'Body') })
  function Home() {
    return h('section', null,
      h('button', { type: 'button', onClick: () => open(false) }, 'Open narrow'),
      h('button', { type: 'button', onClick: () => open(true) }, 'Open wide'))
  }
  return { Component: Home, dispose() {} }
}`

for (const [screen, narrow, wide] of [[{ width: 1280, height: 800 }, 480, 720], [{ width: 360, height: 700 }, null, null]]) {
  test(`an add-on dialog has the width it asks for on a ${screen.width} px screen`, async ({ page }) => {
    await page.setViewportSize(screen)
    await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(MEMBER, { addons: true }) }))
    await mockAddons(page, { apps: [app({ id: 'layers', name: 'layers', title: 'Layers', icon: undefined, generation: 1, mainPage: '/app/addons/layers/home', ui: { entry: `${base}/ui.js`, css: [], sdk: { min: 2, max: 2 }, pages: ['home'] } })] })
    await page.route(`**${base}/ui.js`, route => route.fulfill({ contentType: 'text/javascript', body: MODULE }))
    await page.goto('/app/addons/layers/home')
    const dialog = page.getByRole('dialog', { name: 'Details' })
    for (const [button, width] of [['Open narrow', narrow], ['Open wide', wide]]) {
      await page.getByRole('button', { name: button }).click()
      // The dialog scales while it opens, so its layout width is read.
      const shown = await dialog.evaluate(el => el.offsetWidth)
      if (width) expect(shown).toBe(width)
      else {
        expect(shown).toBeLessThanOrEqual(screen.width)
        expect(shown).toBeGreaterThan(screen.width - 48)
      }
      await page.keyboard.press('Escape')
      await expect(dialog).toHaveCount(0)
    }
  })
}
