import { test, expect } from './coverage-fixtures.js'
import { openNewChat, sendFromHome } from './journey-fixtures.js'

// The chats page against the real test server: the browser, the chats API, the
// conversation service, the agent loop and the mock inference backend. Nothing
// here is stubbed, so a pass means the whole path works.
//
// The mock backend answers every prompt with a fixed reply, and one containing
// MOCK_SLOW_STREAM waits half a second first, which leaves a window to type
// while the turn runs.

const composer = (page) => page.getByTestId('chat-input')
const log = (page) => page.getByRole('region', { name: 'Conversation' })
// A turn runs: the status line shows a busy state (loading, thinking, a tool,
// answering). Sending is left out, since it comes before the turn starts.
const working = (page) => page.locator('[data-testid="chat-state"][data-busy]:not([data-state="sending"])')

// The test server's mock model is not tagged as chat-capable, so the model list
// of the picker is empty. That one list is stubbed; the chat itself is not.
async function offerMockModel(page) {
  await page.route('**/api/models/capabilities', route =>
    route.fulfill({ json: { data: [{ id: 'mock-model', capabilities: ['FLAG_CHAT'] }] } }))
}

async function startChat(page, text) {
  await offerMockModel(page)
  // Home is where a chat starts.
  await sendFromHome(page, text)
}

test.describe('Chats against the real server', () => {
  test('starts a chat, shows the answer and keeps the chat in the list', async ({ page }) => {
    await startChat(page, 'hello there')

    await expect(page).toHaveURL(/\/app\/chats\/[0-9a-f]+$/)
    await expect(log(page).locator('.cx-msg--user').getByTestId('message-content')).toHaveText('hello there')
    // The model's answer arrives as a second, non-user message.
    await expect(log(page).locator('.cx-msg--model').first()).not.toBeEmpty({ timeout: 20_000 })
    await expect(working(page)).toBeHidden({ timeout: 20_000 })
    // The conversations menu (Ctrl K) lists the chat.
    await page.keyboard.press('Control+k')
    await expect(page.getByTestId('chats-row').first()).toBeVisible()
  })

  test('a message typed while the model works is not lost', async ({ page }) => {
    // Two turns of the mock model with its tool steps take about 28 seconds
    // alone, near the default limit; each wait below allows 30 seconds.
    test.setTimeout(90_000)
    await startChat(page, 'MOCK_SLOW_STREAM first')
    await expect(working(page)).toBeVisible()

    await composer(page).fill('second')
    await composer(page).press('Enter')
    await composer(page).fill('third')
    await composer(page).press('Enter')

    // Both reach the model, together and in order: as one waiting batch, or, if
    // the turn ended first, as the message of the next turn.
    await expect(log(page).locator('.cx-msg--user').filter({ hasText: 'second' })).toBeVisible({ timeout: 30_000 })
    await expect(log(page).locator('.cx-msg--user').filter({ hasText: 'third' })).toBeVisible({ timeout: 30_000 })
    await expect(working(page)).toBeHidden({ timeout: 30_000 })
    await expect(page.getByTestId('pending-list')).toBeHidden()
  })

  test('another browser tab sees the same chat', async ({ browser, page }) => {
    await startChat(page, 'shared chat')
    await expect(page).toHaveURL(/\/app\/chats\/[0-9a-f]+$/)
    const url = page.url()
    await expect(log(page).locator('.cx-msg--user').getByTestId('message-content')).toHaveText('shared chat')

    const second = await browser.newPage()
    await offerMockModel(second)
    await second.goto(url)
    await expect(log(second).locator('.cx-msg--user').getByTestId('message-content')).toHaveText('shared chat')
    await second.close()
  })

  test('a file attached to a message lands in the workspace, where the files page finds it', async ({ page }) => {
    const name = `report-${Date.now()}.txt`
    await offerMockModel(page)
    // A file goes with the first message from the empty chat (/new on Home).
    await openNewChat(page)
    test.skip(await page.getByRole('note').filter({ hasText: 'files are off' }).isVisible(), 'files are off on this server build')
    await page.getByTestId('chat-file-input').setInputFiles({ name, mimeType: 'text/plain', buffer: Buffer.from('orbital mechanics notes') })
    await composer(page).fill('summarize the attachment')
    await page.getByRole('button', { name: 'Send' }).click()
    // The message shows at once, before the server has it; the file reaches
    // the workspace with the send, so wait until the message is confirmed
    // (it loses data-sending) before leaving the page, and not just until
    // it shows.
    const sent = log(page).locator('.cx-msg--user').first()
    await expect(sent).toContainText('summarize the attachment', { timeout: 20_000 })
    await expect(sent).not.toHaveAttribute('data-sending', /.*/, { timeout: 20_000 })
    await expect(working(page)).toBeHidden({ timeout: 30_000 })

    await page.goto('/app/files')
    await page.getByRole('searchbox', { name: 'Search your files' }).fill('orbital mechanics')
    await page.getByRole('searchbox', { name: 'Search your files' }).press('Enter')
    await expect(page.getByTestId('ws-hit').filter({ hasText: name }).first()).toBeVisible()
  })
})
