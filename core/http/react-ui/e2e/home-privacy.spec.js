import { test, expect } from './coverage-fixtures.js'
import { noWellKnown } from './home-fixtures.js'
import { offerMockModel } from './journey-fixtures.js'

// The privacy shield under Home's composer rates the chat about to be created,
// with the button and the panel of the chat footer.

const LOCAL = { level: 'local', reasons: [{ code: 'model_local', level: 'local', subject: 'mock-model', change: 'model' }] }
const TOOLS = { level: 'tools', reasons: [{ code: 'web', level: 'tools', subject: 'web', change: 'tools' }] }
const REMOTE = { level: 'remote', reasons: [{ code: 'model_proxy', level: 'remote', subject: 'mock-model', detail: 'cloud-proxy', change: 'model' }] }

async function open(page, answer) {
  await noWellKnown(page, 'nav', 'ui', 'setups', 'home')
  await offerMockModel(page)
  const asked = []
  await page.route('**/api/chats/draft/reach*', (route) => {
    asked.push(new URL(route.request().url()).searchParams)
    const a = answer(new URL(route.request().url()).searchParams)
    return a ? route.fulfill({ json: a }) : route.fulfill({ status: 500, json: {} })
  })
  await page.goto('/app')
  return asked
}

const shield = (page) => page.getByTestId('chat-privacy')

for (const [name, answer, level] of [['local', LOCAL, 'local'], ['tools', TOOLS, 'tools'], ['remote', REMOTE, 'remote'], ['a failed read', null, 'unknown']]) {
  test(`Home shows the level of the next chat: ${name}`, async ({ page }) => {
    await open(page, () => answer)
    await expect(shield(page)).toHaveAttribute('data-level', level, { timeout: 15_000 })
    await shield(page).click()
    await expect(page.getByTestId('chat-privacy-panel')).toHaveAttribute('data-level', level)
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('chat-privacy-panel')).toHaveCount(0)
  })
}

test('Turn off in the panel switches the tool off and reads the level again', async ({ page }) => {
  const asked = await open(page, (q) => ((q.get('builtins_off') || '').includes('web') ? LOCAL : TOOLS))
  await expect(shield(page)).toHaveAttribute('data-level', 'tools', { timeout: 15_000 })
  await shield(page).click()
  await page.getByTestId('chat-privacy-panel').getByRole('button', { name: 'Turn off' }).click()
  await expect(shield(page)).toHaveAttribute('data-level', 'local', { timeout: 15_000 })
  expect(asked.at(-1).get('builtins_off')).toContain('web')
})

test('Change model in the panel opens the model picker of Home', async ({ page }) => {
  await open(page, () => REMOTE)
  await expect(shield(page)).toHaveAttribute('data-level', 'remote', { timeout: 15_000 })
  await shield(page).click()
  await page.getByTestId('chat-privacy-panel').getByRole('button', { name: 'Change model' }).click()
  await expect(page.getByRole('listbox').first()).toBeVisible()
})

test('on a phone the panel is a bottom sheet', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await open(page, () => LOCAL)
  await expect(shield(page)).toHaveAttribute('data-level', 'local', { timeout: 15_000 })
  await shield(page).click()
  await expect(page.getByTestId('chat-privacy-sheet')).toBeVisible()
})
