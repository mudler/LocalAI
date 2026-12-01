import { test, expect } from './coverage-fixtures.js'
import { REACH, LONG_USAGE, openChat, emitUsage } from './privacy-fixtures.js'

// The privacy shield of the chat footer and the two boxes of the footer (the
// context box and the privacy panel), with the API stubbed: the level comes
// from GET /api/chats/{id}/reach, the usage from a faked event stream.

const shield = (page) => page.getByTestId('chat-privacy')
// The box never scrolls sideways, and its content is not wider than it.
async function expectNoSideScroll(box) {
  const m = await box.evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth }))
  expect(m.sw).toBeLessThanOrEqual(m.cw)
}

test.describe('Chat privacy shield', () => {
  const cases = [
    ['local', 'Local only', 'tick', 'Everything in this chat stays on this LocalAI server.'],
    ['tools', 'Tools reach outside', 'bang', 'The model runs here, but some tools send data to other services.'],
    ['remote', 'Leaves this server', 'question', 'Messages go to a service outside this server. Treat them as shared.'],
  ]
  for (const [level, label, glyph, summary] of cases) {
    test(`the ${level} level has its own label, shape and sentence`, async ({ page }) => {
      await openChat(page, { level })
      await expect(shield(page)).toHaveAttribute('data-level', level)
      await expect(shield(page)).toHaveAttribute('aria-label', `Privacy: ${label}`)
      await expect(shield(page)).toHaveAttribute('aria-haspopup', 'dialog')
      await expect(shield(page)).toContainText(label)
      await expect(shield(page).locator('svg.cx-pshield')).toHaveAttribute('data-glyph', glyph)
      await shield(page).click()
      const panel = page.getByRole('dialog', { name: label })
      await expect(panel.getByTestId('chat-privacy-summary')).toHaveText(summary)
      await expect(panel.getByTestId('chat-privacy-reason')).toHaveCount(REACH[level].reasons.length)
    })
  }

  test('the reasons come in the order of the server, with a way to change each one', async ({ page }) => {
    await openChat(page, { level: 'tools' })
    await shield(page).click()
    const rows = page.getByTestId('chat-privacy-reason')
    await expect(rows.nth(0)).toContainText('SSH add-on')
    await expect(rows.nth(0)).toContainText('Uses 1 connection')
    await expect(rows.nth(0).getByRole('link', { name: 'Manage' })).toHaveAttribute('href', '/app/addons?detail=ssh')
    await expect(rows.nth(1)).toContainText('Web search')
    await expect(rows.nth(1).getByRole('button', { name: 'Turn off' })).toBeVisible()
    await expect(rows.nth(2)).toContainText('Model runs on this server')
    await expect(rows.nth(2)).toContainText('qwen3-8b · llama-cpp')
    await expect(rows.nth(2)).toHaveAttribute('data-mark', 'ok')
  })

  test('a failed answer shows the level as not known, never as local', async ({ page }) => {
    await openChat(page, { reach: null })
    await expect(shield(page)).toHaveAttribute('data-level', 'unknown')
    await expect(shield(page)).toHaveAttribute('aria-label', 'Privacy: Not known')
  })

  test('Escape closes the privacy panel and the focus goes back to the shield', async ({ page }) => {
    await openChat(page, { level: 'remote' })
    await shield(page).focus()
    await page.keyboard.press('Enter')
    await expect(shield(page)).toHaveAttribute('aria-expanded', 'true')
    const panel = page.getByRole('dialog', { name: 'Leaves this server' })
    await expect(panel).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(panel).toHaveCount(0)
    await expect(shield(page)).toBeFocused()
  })

  test('the context box opens the privacy panel from its last row', async ({ page }) => {
    await openChat(page, { level: 'tools' })
    await emitUsage(page)
    await page.getByTestId('chat-context-meter').click()
    await page.getByTestId('chat-meter-privacy').click()
    await expect(page.getByTestId('chat-meter-details')).toHaveCount(0)
    await expect(page.getByRole('dialog', { name: 'Tools reach outside' })).toBeVisible()
  })

  for (const [width, height] of [[1280, 800], [390, 844]]) {
    test(`both boxes fit at ${width} px: no sideways scroll, long names cut with their full text in a title`, async ({ page }) => {
      await page.setViewportSize({ width, height })
      await openChat(page, { level: 'remote' })
      await emitUsage(page)
      await page.getByTestId('chat-context-meter').click()
      const details = page.getByTestId('chat-meter-details')
      await expect(details).toBeVisible()
      await expectNoSideScroll(details)
      const model = details.getByTestId('chat-meter-model').locator('dd')
      await expect(model).toHaveAttribute('title', LONG_USAGE.model)
      // The value is cut inside the box: its right edge is inside the box.
      const [box, cell] = await Promise.all([details.boundingBox(), model.boundingBox()])
      expect(cell.x + cell.width).toBeLessThanOrEqual(box.x + box.width + 0.5)
      await expect(details.getByTestId('chat-meter-in').locator('dd')).toBeInViewport()
      // At 1280 the box is tall enough for all of it: no scroll at all.
      if (width === 1280) {
        const m = await details.evaluate((el) => ({ sh: el.scrollHeight, ch: el.clientHeight }))
        expect(m.sh).toBeLessThanOrEqual(m.ch)
      }
      await page.keyboard.press('Escape')
      await expect(details).toHaveCount(0)

      await shield(page).click()
      const panel = page.getByTestId('chat-privacy-panel')
      await expect(panel).toBeVisible()
      await expectNoSideScroll(panel)
    })
  }
})
