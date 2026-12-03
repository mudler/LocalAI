import { test, expect } from './coverage-fixtures.js'
import { installAgents, TRIGGERS } from './agents-fixtures.js'

// The triggers pages: the list with its history, a trigger, and the form.

const row = (page, name) => page.locator(`[data-task="${name}"]`)

test.describe('Triggers list', () => {
  test('lists the triggers with their schedule, agent and last runs, and the history of every run', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/triggers')
    await expect(page.getByTestId('jobs-page')).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Automations', level: 1 })).toBeVisible()

    await expect(row(page, 'Morning digest')).toContainText('Every weekday at 09:00 (Europe/Rome)')
    await expect(row(page, 'Morning digest')).toContainText('research-assistant')
    await expect(row(page, 'Morning digest')).toContainText('Last run failed')
    await expect(row(page, 'New contracts')).toContainText('When a file arrives in /Contracts')
    await expect(row(page, 'New contracts').getByRole('switch')).toHaveAttribute('aria-checked', 'false')

    const history = page.getByTestId('jobs-history')
    await expect(history.locator('[data-job]')).toHaveCount(4)
    await expect(history.locator('[data-job="r1"]')).toContainText('the agent was deleted')
    await expect(history.locator('[data-job="rs"]')).toContainText('daily cap reached')
    await expect(page.getByTestId('jobs-summary')).toContainText('runs in the last 7 days')
  })

  test('filters the history by status and by trigger', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/triggers')
    const history = page.getByTestId('jobs-history')
    await page.locator('[data-filter="failed"]').click()
    await expect(history.locator('[data-job]')).toHaveCount(1)
    await page.locator('[data-filter="all"]').click()
    await page.getByLabel('Trigger', { exact: true }).selectOption('t2')
    await expect(history.locator('[data-job]')).toHaveCount(1)
    await expect(history.locator('[data-job="rf"]')).toBeVisible()
  })

  test('a history row opens to the reason and a link to the chat it started', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/triggers')
    await page.getByRole('button', { name: /Details for the run of Morning digest/ }).first().click()
    const detail = page.getByTestId('job-detail').first()
    await expect(detail).toContainText('the agent was deleted')
    await detail.getByRole('link', { name: 'Open the chat' }).click()
    await expect(page).toHaveURL(/\/app\/chats\/c2$/)
  })

  test('turns a trigger on and off, and runs it now', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/triggers')
    await row(page, 'New contracts').getByRole('switch').click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/t2/enable')).toBe(true)
    await row(page, 'Morning digest').getByRole('button', { name: 'Run now' }).click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/t1/run')).toBe(true)
    await row(page, 'Morning digest').getByRole('switch').click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/t1/disable')).toBe(true)
  })

  test('deletes a trigger after asking', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/triggers')
    await row(page, 'New contracts').getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toContainText('Delete New contracts?')
    await dialog.getByRole('button', { name: 'Delete' }).click()
    await expect(row(page, 'New contracts')).toHaveCount(0)
    expect(s.calls.some(c => c.method === 'DELETE' && c.url === '/api/chats/triggers/t2')).toBe(true)
  })

  test('confirms and dismisses a trigger a chat proposed', async ({ page }) => {
    const s = await installAgents(page, { proposals: [{ id: 'p1', name: 'Weekly digest', prompt: 'Summarise the week.', kind: 'schedule', summary: 'Every Friday at 17:00' }] })
    await page.goto('/app/triggers')
    const proposal = page.getByTestId('proposal-row')
    await expect(proposal).toContainText('Weekly digest')
    await expect(proposal).toContainText('Every Friday at 17:00')
    await proposal.getByRole('button', { name: 'Confirm' }).click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/proposals/p1/confirm')).toBe(true)
    await expect(page.getByTestId('proposals')).toHaveCount(0)
  })

  test('dismisses a proposal without creating a trigger', async ({ page }) => {
    const s = await installAgents(page, { proposals: [{ id: 'p1', name: 'Weekly digest', prompt: 'Go.', kind: 'schedule', summary: 'Every Friday at 17:00' }] })
    await page.goto('/app/triggers')
    await page.getByTestId('proposal-row').getByRole('button', { name: 'Dismiss' }).click()
    await expect.poll(() => s.calls.some(c => c.method === 'DELETE' && c.url === '/api/chats/triggers/proposals/p1')).toBe(true)
  })

  test('with no triggers it explains what one is', async ({ page }) => {
    await installAgents(page, { triggers: [] })
    await page.goto('/app/triggers')
    await expect(page.getByTestId('jobs-empty')).toBeVisible()
    await page.getByTestId('jobs-empty').getByRole('button', { name: 'New automation' }).click()
    await expect(page).toHaveURL(/\/app\/automations\/new$/)
  })

  test('with no automations it offers templates, and one starts the wizard with its start and prompt', async ({ page }) => {
    await installAgents(page, { triggers: [] })
    await page.goto('/app/automations')
    const list = page.getByTestId('au-templates')
    await expect(list.getByRole('listitem')).toHaveCount(3)
    await page.getByTestId('au-template-morning').getByRole('link', { name: 'Use this' }).click()
    await expect(page).toHaveURL(/\/app\/automations\/new\?template=morning$/)
    await expect(page.locator('#au-prompt')).toHaveValue(/write a short plan for my day/)
    await expect(page.getByTestId('au-sentence')).toContainText(/weekday|08:00|schedule|time/i)
  })

  test('says why the page is unavailable when triggers are off', async ({ page }) => {
    await installAgents(page)
    await page.route(/\/api\/chats\/triggers(\?.*)?$/, route => route.fulfill({ status: 409, json: { error: { message: 'Triggers are off on this server.', type: 'triggers_off', code: 409 } } }))
    await page.goto('/app/triggers')
    await expect(page.getByRole('note')).toContainText('Triggers are off on this server.')
  })

  test('the old addresses redirect', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/chats/triggers')
    await expect(page).toHaveURL(/\/app\/automations$/)
    await page.goto('/app/agent-jobs/tasks/t1')
    await expect(page).toHaveURL(/\/app\/automations$/)
  })
})

test.describe('A trigger', () => {
  test('opens in the editor with its prompt, and its runs open the chat they started', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/triggers/t1')
    await expect(page).toHaveURL(/\/app\/automations\/t1$/)
    await expect(page.getByTestId('au-editor-name')).toHaveText('Morning digest')
    await page.getByTestId('au-node-do').click()
    await expect(page.getByTestId('au-agent-pick')).toHaveValue('a1')
    await expect(page.getByTestId('au-instructions')).toHaveValue('Summarise yesterday.')
    await page.getByTestId('au-tab-runs').click()
    const runs = page.getByTestId('au-trigger-runs')
    await expect(runs.locator('tbody tr')).toHaveCount(3)
    await runs.getByRole('link', { name: "Open the agent's chat" }).nth(1).click()
    await expect(page).toHaveURL(/\/app\/chats\/c7$/)
  })

  test('a file trigger names the folder it watches', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/automations/t2')
    await page.getByTestId('au-node-start').click()
    await expect(page.getByLabel('Folder in your files')).toHaveValue('/Contracts')
    await expect(page.getByLabel('Quiet period (seconds)')).toHaveValue('30')
  })

  test('runs now, turns off and deletes', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-test-run').click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/t1/run')).toBe(true)
    await page.getByTestId('au-tab-edit').click()
    await page.getByTestId('au-editor-switch').click()
    await expect.poll(() => s.calls.some(c => c.url === '/api/chats/triggers/t1/disable')).toBe(true)
    await page.getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page).toHaveURL(/\/app\/automations$/)
    expect(s.calls.some(c => c.method === 'DELETE' && c.url === '/api/chats/triggers/t1')).toBe(true)
  })

  test('a trigger that does not exist says so', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/triggers/nope')
    await expect(page.getByTestId('au-missing')).toBeVisible()
  })
})

const DESTINATIONS = {
  connections: [
    { id: 'c1', kind: 'telegram', kind_title: 'Telegram', addon: 'telegram', name: 'Team bot', enabled: true, can_receive_reports: true, talkback_allowed: true,
      channels: [{ id: '-100', label: 'General' }, { id: '-200', label: 'Ops' }] },
    { id: 'c2', kind: 'code', name: 'Code host', enabled: true, can_receive_reports: false, talkback_allowed: false, channels: [], reason: 'tool_only' },
  ],
}

const put = (s) => s.calls.filter(c => c.method === 'PUT').pop()

test.describe('Trigger form', () => {
  test('creates a schedule automation with a preview of its next times', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-schedule').click()
    await expect(page.getByTestId('au-next')).toContainText('Next:')
    await page.getByLabel('Agent', { exact: true }).selectOption('a1')
    await page.getByLabel('What should it do?').fill('Recap the day.')
    await page.getByLabel('Name', { exact: true }).fill('Evening recap')
    await page.getByTestId('au-save').click()
    await expect(page).toHaveURL(/\/app\/automations\/t\d+$/)
    expect(s.calls.find(c => c.method === 'POST').body).toMatchObject({
      name: 'Evening recap', prompt: 'Recap the day.', kind: 'schedule', schedule: 'daily 08:00', agent_id: 'a1', enabled: true,
    })
  })

  test('a file automation asks for a folder', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-file').click()
    await page.getByLabel('Folder in your files').fill('/Contracts')
    await page.getByLabel('Quiet period (seconds)').fill('45')
    await page.getByLabel('What should it do?').fill('Read it.')
    await page.getByTestId('au-save').click()
    await expect.poll(() => s.calls.find(c => c.method === 'POST')?.body).toMatchObject({ kind: 'file', folder: '/Contracts', quiet_seconds: 45, prompt: 'Read it.' })
  })

  test('a file automation says that an agent with No files cannot open the files that arrive', async ({ page }) => {
    const { AGENTS } = await import('./agents-fixtures.js')
    await installAgents(page, { agents: AGENTS.map(x => (x.id === 'a2' ? { ...x, builtins_off: ['files'] } : x)) })
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-file').click()
    await expect(page.getByTestId('aj-folder-nofiles')).toHaveCount(0)
    await page.getByLabel('Agent', { exact: true }).selectOption('a2')
    await expect(page.getByTestId('aj-folder-nofiles')).toContainText('cannot open it')
    await page.getByLabel('Agent', { exact: true }).selectOption('a1')
    await expect(page.getByTestId('aj-folder-nofiles')).toHaveCount(0)
  })

  test('shows the reason of a schedule the server cannot read', async ({ page }) => {
    await installAgents(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-schedule').click()
    await page.getByLabel('When', { exact: true }).selectOption('cron')
    await page.getByLabel('Cron (five fields)').fill('25:00')
    await expect(page.getByRole('alert')).toContainText('hour must be 0 to 23')
  })

  test('renames an automation and saves it with PUT', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/t1')
    await expect(page.getByTestId('au-name')).toHaveValue('Morning digest')
    await page.getByTestId('au-name').fill('Morning digest 2')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(put(s)).toMatchObject({ url: '/api/chats/triggers/t1', body: { name: 'Morning digest 2', schedule: 'weekdays 09:00', agent_id: 'a1' } })
  })

  test('moves the reports of a trigger to an approved channel, and sends the delivery only when it changed', async ({ page }) => {
    const s = await installAgents(page, { destinations: DESTINATIONS })
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-node-do').click()
    await expect(page.getByTestId('aj-delivery-unusable')).toContainText('Code host (code): a service for tools')
    const where = page.getByLabel('Where runs report')
    await expect(where.locator('option')).toHaveText(['Inbox', 'Channel General', 'Channel Ops'])
    expect(s.calls.find(c => c.url === '/api/chats/triggers/destinations')?.search).toContain('trigger=t1')
    await where.selectOption({ label: 'Channel Ops' })
    await page.getByLabel('When to report').selectOption('on_change')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(put(s).body.delivery).toEqual({ target: 'channel', connection: 'c1', channel: '-200', mode: 'on_change' })
  })

  test('leaves the delivery out of a save that does not touch it', async ({ page }) => {
    const s = await installAgents(page, { destinations: DESTINATIONS })
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-name').fill('Renamed')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(put(s).body).not.toHaveProperty('delivery')
  })

  test('keeps the channel a trigger reports to, or clears it back to the Inbox', async ({ page }) => {
    const triggers = structuredClone(TRIGGERS)
    triggers[0].delivery = { target: 'channel', channel_label: 'General', connection_name: 'Team bot', connection_kind_title: 'Telegram', connection_id: 'c1', state: 'ok', mode: 'always' }
    const dest = structuredClone(DESTINATIONS)
    dest.connections[0].channels[0].current = true
    const s = await installAgents(page, { triggers, destinations: dest })
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-node-do').click()
    const where = page.getByLabel('Where runs report')
    await expect(where.locator('option')).toHaveText(['Keep: Channel General - Team bot (Telegram)', 'Inbox', 'Channel Ops'])
    await expect(where).toHaveValue('keep')
    await where.selectOption({ label: 'Inbox' })
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(put(s).body.delivery).toEqual({ target: 'inbox', mode: 'always' })
  })

  test('sets the time limit of a run, shows it as a default when empty, and keeps it on save', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/t1')
    await page.locator('.au-about-adv > summary').click()
    const limit = page.getByLabel('Stop each run after', { exact: true })
    await expect(limit).toHaveValue('30m')
    await limit.fill('')
    await expect(limit).toHaveAttribute('placeholder', 'default')
    await limit.fill('45m')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(put(s).body.run_limit).toBe('45m')
  })

  test('needs something to do', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-schedule').click()
    await page.getByTestId('au-save').click()
    expect(s.calls.some(c => c.method === 'POST')).toBe(false)
    await expect(page.getByTestId('au-problem')).toBeVisible()
  })
})
