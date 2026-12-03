import { test, expect } from './coverage-fixtures.js'
import { installAgents } from './agents-fixtures.js'

// The Automations list and the wizard of a new automation.

const CATALOG = {
  starts: [
    { kind: 'schedule', builtin: true, fields: [{ path: 'time', type: 'time', label: 'Time' }] },
    { kind: 'file', builtin: true, fields: [{ path: 'name', type: 'text', label: 'Name' }] },
    {
      kind: 'event', addon: 'rooms', addon_title: 'Rooms', type: 'rooms.booking.created', label: 'A room is booked', watchable: true,
      fields: [{ path: 'title', type: 'text', label: 'Title', example: 'Standup' }, { path: 'guests', type: 'number', label: 'Guests', example: 3 }],
    },
  ],
  actions: [], agents: [],
}

async function install(page) {
  const s = await installAgents(page)
  await page.route(/\/api\/chats\/automations\/catalog(\?.*)?$/, route => route.fulfill({ json: CATALOG }))
  await page.route(/\/api\/chats\/automations$/, route => route.fulfill({
    json: { automations: [{ id: 't1', start: 'schedule', does: 'ask', status: 'needs_attention' }] },
  }))
  await page.route(/\/api\/chats\/triggers\/sources(\?.*)?$/, route => route.fulfill({
    json: { sources: [{ id: 'rooms', title: 'Rooms', events: [{ type: 'rooms.booking.created', lifecycle: 'created', label: 'A room is booked' }] }] },
  }))
  return s
}

const posted = (s) => s.calls.find(c => c.method === 'POST' && c.url === '/api/chats/triggers')

test.describe('Automations', () => {
  test('the list shows a status and filters by it', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations')
    await expect(page.locator('[data-task="Morning digest"]')).toContainText('Last run failed')
    await expect(page.locator('[data-task="Morning digest"]')).not.toContainText('Needs attention')
    await page.getByTestId('au-filter-state-needs_attention').click()
    await expect(page.locator('[data-task]')).toHaveCount(1)
    await page.getByTestId('new-automation').click()
    await expect(page).toHaveURL(/\/app\/automations\/new$/)
  })

  test('a webhook is made with its fields, a condition and a pasted secret, then shows where to call it', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-webhook').click()
    await page.getByLabel('Use a secret from the service').check()
    await page.getByTestId('au-own-secret').fill('short')
    await page.getByLabel('What should it do?').fill('Tell me about the visit.')
    await page.getByTestId('au-save').click()
    await expect(page.getByTestId('au-problem')).toContainText('at least 16')
    await page.getByTestId('au-own-secret').fill('a-long-enough-secret')
    await page.getByLabel('Sample', { exact: true }).fill('{"kind":"room","name":"Sam"}')
    await page.getByTestId('au-read').click()
    await expect(page.getByTestId('au-field')).toHaveCount(2)
    await page.getByTestId('au-add-condition').click()
    await page.getByLabel('Operator').selectOption('matches')
    await page.getByLabel('Pattern').fill('^ro')
    await expect(page.getByTestId('au-verdict')).toHaveText('Matches the sample.')
    await page.getByTestId('au-save').click()
    await expect(page.getByTestId('au-created')).toContainText('Here is where to call it')
    const { body } = posted(s)
    expect(body.source).toBe('webhook')
    expect(body.secret).toBe('a-long-enough-secret')
    expect(body.fields.map(f => f.path)).toEqual(['kind', 'name'])
    expect(body.conditions).toEqual([{ path: 'kind', type: 'text', op: 'matches', value: '^ro' }])
  })

  test('a reminder watches the changes of an add-on', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/new')
    await page.getByLabel('What changes').selectOption('rooms')
    await page.getByTestId('au-choice-remind').click()
    await page.getByTestId('au-save').click()
    await expect(page).toHaveURL(/\/app\/automations\/t\d+$/)
    const { body } = posted(s)
    expect(body.kind).toBe('event')
    expect(body.source).toBe('rooms')
    expect(body.watch).toBeTruthy()
  })
})
