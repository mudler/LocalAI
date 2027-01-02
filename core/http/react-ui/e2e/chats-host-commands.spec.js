import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'
import { app, installedAddon, mockAddons } from './addons-fixtures.js'

// The "Run on this machine" row of a chat's Tools menu: an administrator runs
// the commands of one chat on this machine instead of in the Sandbox. The API
// is stubbed. It is hidden when no add-on isolates commands, and a person who
// may not turn it on sees why.

const SHOTS = process.env.HC_SHOT_DIR
const shot = async (page, name) => {
  if (!SHOTS) return
  for (const theme of ['light', 'dark']) {
    await page.evaluate(t => document.documentElement.setAttribute('data-theme', t), theme)
    await page.waitForTimeout(300)
    await page.screenshot({ path: `${SHOTS}/${name}-${theme}.png` })
  }
}

const RUNNER = app({
  id: 'sandbox', name: 'sandbox', title: 'Sandbox', description: 'Runs commands.', mainPage: undefined, shadows: ['bash'], tools: ['bash'], toolCount: 1,
})
const DETAIL = {
  id: 'c1', title: 'Modelling', model: 'qwen3-8b', kind: 'chat', created: '2026-10-30T10:00:00Z', updated: '2026-10-30T10:00:00Z',
  running: false, last_turn: 'done', pending: [],
}
const isolated = { addons: [{ id: 'sandbox', tools: 2, off: false }], commands: 'available', commands_provider: 'sandbox', commands_isolation: 'isolated', commands_host_exec: 'ask', execution_status: { readiness: 'available', isolation: 'isolated' } }
const onHost = { addons: [{ id: 'sandbox', tools: 1, off: false }], commands: 'available', commands_provider: 'builtin', commands_isolation: 'host', commands_consent: 'ask', commands_host_exec: 'ask', commands_host_chosen: true }
const hcView = (over = {}) => ({ available: true, allowed: true, selected: false, active: false, ...over })

async function stubChat(page, view, { addons = isolated } = {}) {
  await mockAddons(page, { apps: [RUNNER], installed: [installedAddon({ id: 'sandbox', title: 'Sandbox' })] })
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: [] } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: DETAIL }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [{ ...DETAIL, pending: undefined }], persistent: true, files: true, files_reason: '' } }))
  const state = { view, puts: [], putStatus: 0, addons }
  await page.route('**/api/chats/c1/addons', route => route.fulfill({ json: state.addons }))
  await page.route('**/api/chats/c1/events', route => route.fulfill({ status: 200, headers: { 'Content-Type': 'text/event-stream' }, body: '' }).catch(() => {}))
  await page.route('**/api/chats/c1/host-commands', route => {
    if (route.request().method() === 'PUT') {
      const { enabled } = route.request().postDataJSON()
      state.puts.push(enabled)
      if (state.putStatus) return route.fulfill({ status: state.putStatus, json: { error: { type: state.putStatus === 403 ? 'authorization_error' : 'host_commands_off', message: 'no' } } })
      state.view = { ...state.view, selected: enabled, active: enabled, consent: enabled ? 'ask' : '' }
      state.addons = enabled ? onHost : isolated
      return route.fulfill({ json: state.view })
    }
    return route.fulfill({ json: state.view })
  })
  return state
}

async function openMenu(page) {
  await page.goto('/app/chats/c1')
  await page.getByTestId('chat-tools-button').click()
  return page.getByTestId('chat-host-commands')
}

test.describe('Run the commands of a chat on this machine', () => {
  test.beforeEach(async ({ page }) => { await mockChat(page) })

  test('is off by default and says the commands run in the sandbox', async ({ page }) => {
    await stubChat(page, hcView())
    const row = await openMenu(page)
    await expect(row).toContainText('Run on this machine')
    await expect(row.getByTestId('chat-host-commands-switch')).toHaveAttribute('aria-checked', 'false')
    await expect(row.getByTestId('chat-host-commands-note')).toContainText('run in the sandbox')
    await expect(row.getByTestId('chat-host-commands-warning')).toHaveCount(0)
    await shot(page, 'hc-off')
  })

  test('turning it on asks the server, warns that nothing is isolated and says each command waits for a yes', async ({ page }) => {
    const state = await stubChat(page, hcView())
    const row = await openMenu(page)
    await row.getByTestId('chat-host-commands-switch').click()
    await expect.poll(() => state.puts).toEqual([true])
    await expect(row.getByTestId('chat-host-commands-switch')).toHaveAttribute('aria-checked', 'true')
    await expect(row.getByTestId('chat-host-commands-warning')).toContainText('No isolation')
    await expect(row.getByTestId('chat-host-commands-warning')).toContainText('Each command waits for your yes.')
    await expect(row.getByTestId('chat-host-commands-note')).toContainText('directly on this machine')
    await shot(page, 'hc-on')
    await row.getByTestId('chat-host-commands-switch').click()
    await expect.poll(() => state.puts).toEqual([true, false])
    await expect(row.getByTestId('chat-host-commands-warning')).toHaveCount(0)
  })

  test('a person who may not turn it on sees a disabled switch and the reason', async ({ page }) => {
    const state = await stubChat(page, hcView({ allowed: false, reason: 'only an administrator' }))
    const row = await openMenu(page)
    await expect(row.getByTestId('chat-host-commands-switch')).toBeDisabled()
    await expect(row.getByTestId('chat-host-commands-why')).toContainText('Only an administrator can turn this on')
    expect(state.puts).toEqual([])
    await shot(page, 'hc-not-allowed')
  })

  test('a chat that has it on can always be put back in the sandbox', async ({ page }) => {
    const state = await stubChat(page, hcView({ allowed: false, selected: true, active: false }))
    const row = await openMenu(page)
    await expect(row.getByTestId('chat-host-commands-switch')).toBeEnabled()
    await expect(row.getByTestId('chat-host-commands-inactive')).toContainText('still run in the sandbox')
    await row.getByTestId('chat-host-commands-switch').click()
    await expect.poll(() => state.puts).toEqual([false])
  })

  test('shows the server refusal in words and keeps the switch off', async ({ page }) => {
    const state = await stubChat(page, hcView())
    state.putStatus = 409
    const row = await openMenu(page)
    await row.getByTestId('chat-host-commands-switch').click()
    await expect(row.getByTestId('chat-host-commands-error')).toContainText('does not run commands on this machine')
    await expect(row.getByTestId('chat-host-commands-switch')).toHaveAttribute('aria-checked', 'false')
  })

  test('is hidden when no add-on isolates commands', async ({ page }) => {
    await stubChat(page, hcView({ available: false, allowed: true }), { addons: { addons: [], commands: 'available', commands_provider: 'builtin', commands_isolation: 'host', commands_host_exec: 'on' } })
    await page.goto('/app/chats/c1')
    await page.getByTestId('chat-tools-button').click()
    await expect(page.getByTestId('chat-host-commands')).toHaveCount(0)
  })
})
