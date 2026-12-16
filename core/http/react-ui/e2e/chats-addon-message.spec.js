import { test, expect } from './coverage-fixtures.js'
import { mockConnectorThread, AT } from './chats-connector-thread.js'

// A message that an add-on posted into a chat is marked as the add-on's, shows
// its words as plain text, and records one choice of the person with the
// own-session header. The API is stubbed.

const CHAT = { id: 'am1', title: 'Build watch', model: 'qwen3-8b', kind: 'chat', created: AT(0), updated: AT(2), running: false, last_turn: 'done' }

async function open(page, addon) {
  const messages = [
    { seq: 1, turn: 1, role: 'user', text: 'watch the build', at: AT(0) },
    { seq: 2, turn: 1, role: 'assistant', text: 'I will.', at: AT(1) },
    { seq: 3, turn: 1, role: 'addon', text: 'The build failed. [Fix](https://example.test)', addon, at: AT(2) },
  ]
  await mockConnectorThread(page, { chats: [CHAT], messages: { am1: messages } })
  const clicks = []
  await page.route('**/api/chats/am1/addon-actions', (route) => {
    const req = route.request()
    clicks.push({ confirm: req.headers()['x-localai-confirm'], body: req.postDataJSON() })
    return route.fulfill({ json: { label: 'Retry' } })
  })
  await page.goto('/app/chats/am1')
  return clicks
}

test.describe('A message an add-on posted', () => {
  test('is marked, is plain text, and takes one choice', async ({ page }) => {
    const clicks = await open(page, { id: 'ci-watch', open: true, actions: [{ token: 't1', label: 'Retry' }, { token: 't2', label: 'Ignore' }] })
    const message = page.getByTestId('addon-message')
    await expect(message).toContainText('From the add-on ci-watch')
    await expect(message).toContainText('[Fix](https://example.test)')
    await expect(message.locator('a')).toHaveCount(0)
    await message.getByRole('button', { name: 'Retry' }).click()
    await expect(message.getByTestId('addon-answered')).toHaveText('You chose: Retry')
    await expect(message.getByRole('button', { name: 'Ignore' })).toBeDisabled()
    expect(clicks).toEqual([{ confirm: 'am1', body: { token: 't1' } }])
  })

  test('says when its actions have ended', async ({ page }) => {
    await open(page, { id: 'ci-watch', actions: [{ token: 't1', label: 'Retry' }] })
    await expect(page.getByTestId('addon-closed')).toBeVisible()
    await expect(page.getByTestId('addon-action')).toHaveCount(0)
  })
})
