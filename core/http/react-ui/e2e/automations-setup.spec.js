import { test, expect } from './coverage-fixtures.js'
import { installAgents, TRIGGERS } from './agents-fixtures.js'
import { installWorkflows } from './workflows-fixtures.js'

// A watched event of an add-on declares what its start must choose. The
// wizard and the editor render those choices from the declaration, and fill
// the lists the add-on only knows at run time from describe.

const CONNECTIONS = [{ id: 'c1', label: 'Front desk' }, { id: 'c2', label: 'Back office' }]
const starts = (connections) => [
  {
    kind: 'event', addon: 'rooms', addon_title: 'Rooms', type: 'rooms.note.received', label: 'A note arrives', detect: 'watch', describes: true,
    fields: [{ path: 'note.subject', type: 'text', label: 'Subject', example: 'Hello' }],
    setup: [
      { name: 'account', type: 'connection', label: 'Account', choices: connections },
      { name: 'shelf', type: 'choice', label: 'Shelf', from: 'describe' },
      { name: 'tag', type: 'text', label: 'Tag', optional: true },
    ],
  },
]

const STORED = {
  id: 't7', name: 'Notes', prompt: 'Read it.', kind: 'event', source: 'rooms', event_type: 'rooms.note.received', enabled: true,
  agent_id: 'a1', setup: { account: 'c1', shelf: 'in' }, conditions: [], hook_path: '/api/chats/hooks/x',
}

async function install(page, { connections = CONNECTIONS, triggers = TRIGGERS } = {}) {
  const s = await installAgents(page, { triggers })
  await installWorkflows(page, s, {})
  s.describes = []
  await page.route(/\/api\/chats\/automations\/catalog(\?.*)?$/, route => route.fulfill({ json: { starts: starts(connections), actions: [], agents: [] } }))
  await page.route(/\/api\/chats\/automations\/catalog\/describe(\?.*)?$/, route => {
    const body = route.request().postDataJSON()
    s.describes.push(body)
    const shelves = body.setup.account === 'c2' ? [{ id: 'archive', label: 'Archive' }] : [{ id: 'in', label: 'Incoming' }, { id: 'old', label: 'Old' }]
    return route.fulfill({ json: { choices: { shelf: shelves }, fields: [{ path: 'note.colour', type: 'text', label: 'Colour' }] } })
  })
  await page.route(/\/api\/chats\/triggers\/sources(\?.*)?$/, route => route.fulfill({ json: { sources: [] } }))
  return s
}

const call = (s, method, url) => s.calls.filter(c => c.method === method && c.url === url).pop()

test.describe('Automation start choices', () => {
  test('the wizard asks for what the event declares and saves it', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations/new')
    await page.getByLabel('What changes').selectOption('rooms')
    await expect(page.getByLabel('Shelf')).toBeDisabled()
    await page.getByLabel('What should it do?').fill('Sum it up.')
    await page.getByTestId('au-save').click()
    await expect(page.getByTestId('au-problem')).toContainText('Choose Account.')
    await page.getByLabel('Account').selectOption('c1')
    await expect(page.getByLabel('Shelf')).toBeEnabled()
    await page.getByLabel('Shelf').selectOption('in')
    if (process.env.SHOTS_DIR) await page.screenshot({ path: `${process.env.SHOTS_DIR}/wizard-setup.png`, fullPage: true })
    await page.getByLabel('Tag (optional)').fill('visit')
    await expect(page.getByTestId('au-data')).toContainText('note.colour')
    await page.getByTestId('au-save').click()
    await expect(page).toHaveURL(/\/app\/automations\/t\d+$/)
    const { body } = call(s, 'POST', '/api/chats/triggers')
    expect(body.event_type).toBe('rooms.note.received')
    expect(body.setup).toEqual({ account: 'c1', shelf: 'in', tag: 'visit' })
    expect(s.describes[0]).toMatchObject({ addon: 'rooms', type: 'rooms.note.received', setup: { account: 'c1' } })
  })

  test('another connection starts its own list over', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/new')
    await page.getByLabel('What changes').selectOption('rooms')
    await page.getByLabel('Account').selectOption('c1')
    await page.getByLabel('Shelf').selectOption('old')
    await page.getByLabel('Account').selectOption('c2')
    await expect(page.getByLabel('Shelf')).toHaveValue('')
    await expect(page.getByLabel('Shelf')).toContainText('Archive')
  })

  test('with no connection it says where to add one', async ({ page }) => {
    await install(page, { connections: [] })
    await page.goto('/app/automations/new')
    await page.getByLabel('What changes').selectOption('rooms')
    await expect(page.getByTestId('au-setup-noconnection').getByRole('link', { name: 'Add a connection' })).toHaveAttribute('href', /\/app\/chats\/connectors$/)
  })

  test('the editor shows the stored choices and saves a change', async ({ page }) => {
    const s = await install(page, { triggers: [...TRIGGERS, STORED] })
    await page.goto('/app/automations/t7')
    await page.getByTestId('au-node-start').click()
    await expect(page.getByLabel('Account')).toHaveValue('c1')
    if (process.env.SHOTS_DIR) await page.screenshot({ path: `${process.env.SHOTS_DIR}/editor-setup.png`, fullPage: true })
    await expect(page.getByLabel('Shelf')).toHaveValue('in')
    await page.getByLabel('Shelf').selectOption('old')
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(call(s, 'PUT', '/api/chats/triggers/t7').body.setup).toEqual({ account: 'c1', shelf: 'old' })
  })
})
