import { test, expect } from './coverage-fixtures.js'
import { ADMIN, MEMBER, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// The page of one add-on, /app/addons/<id>: its tabs, the old addresses that
// open it, the tools of an agent and the prompt after an install. The add-on
// and the API are stubbed.

const DELEGABLE = ['agent.run', 'agent.result', 'connector.notify', 'inbox.post']

const tool = (name, writes, source, sourceKind, title, description) => ({ name, writes, defaultOn: !writes, hash: `h-${name}`, source, sourceKind, title, description })
const OWN = [
  tool('addon__planner__list_beds', false, 'Garden Planner', 'addon', 'List the beds', 'Reads every bed and what grows in it.'),
  tool('addon__planner__add_task', true, 'Garden Planner', 'addon', 'Add a task', 'Writes a task to the plan.'),
]
const TOOLS = {
  ag1: [...OWN,
    tool('web_search', false, 'Web', 'builtin', 'Search the web', 'Looks up pages.'),
    tool('send_file', true, 'Files', 'builtin', 'Send a file', 'Sends a file to a chat.'),
    tool('forecast', false, 'weather', 'mcp', 'Weather forecast', 'The forecast for a place.')],
  ag2: [...OWN, { name: 'web_search', writes: false, defaultOn: true, hash: 'h-web_search' }],
}
const AGENTS = [{ id: 'ag1', name: 'Gardener' }, { id: 'ag2', name: 'Reporter' }]
const SAVED = { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', toolNamesShown: true }

async function open(page, path, { user = ADMIN, delegable = DELEGABLE, stored = {}, agents = AGENTS, bindings = [], failures = 0 } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, { addons: true }) }))
  const addon = { id: 'planner', name: 'planner', title: 'Garden Planner', description: 'Plans the beds.', icon: undefined }
  await mockAddons(page, {
    apps: [app({ ...addon, mainPage: '/app/addons/planner/home', delegable, tools: ['list_beds', 'add_task'], admin: user.role === 'admin' ? { canStart: false, canStop: true, managementUrl: '/app/addons?manage=planner' } : undefined })],
    installed: [installedAddon({ ...addon })],
  })
  const state = { writes: [], failures }
  await page.route(/\/api\/addons\/planner\/delegation(\?.*)?$/, route => {
    const req = route.request()
    if (req.method() !== 'GET') state.writes.push({ method: req.method(), body: req.postDataJSON?.() })
    else if (state.failures > 0) { state.failures -= 1; return route.fulfill({ status: 500, json: { error: { message: 'the store is busy' } } }) }
    const pick = new URL(req.url()).searchParams.get('agent')
    const kept = stored.delegatedAgents || []
    return route.fulfill({ json: {
      asks: delegable, delegation: '', binding: '', model: '', bindings, agents, severalAgents: true,
      toolCalls: false, conversations: false, inbox: false, toolNamesShown: false,
      ...stored, delegatedAgents: kept, agent: kept[0]?.agent || '',
      toolChoices: TOOLS[pick || kept[0]?.agent] || [], toolActs: ['act.addons:planner'],
    } })
  })
  await page.goto(path)
  return state
}

const both = { ...SAVED, delegatedAgents: [{ agent: 'ag1', agentTools: ['addon__planner__list_beds', 'addon__planner__add_task', 'web_search'] }, { agent: 'ag2', agentTools: [] }] }
const count = (page) => page.getByTestId('tool-count')

test.describe('The page of an add-on', () => {
  test('a card of the list opens the page, and the old addresses open its tabs', async ({ page }) => {
    await open(page, '/app/addons')
    await page.locator('[data-testid="addon-tile"][data-app="planner"] .ao-tile__open').click()
    await expect(page).toHaveURL(/\/app\/addons\/planner$/)
    await expect(page.getByRole('heading', { level: 1, name: 'Garden Planner' })).toBeVisible()
    await expect(page.getByTestId('addon-open')).toHaveAttribute('href', '/app/addons/planner/home')

    await page.goto('/app/addons?detail=planner')
    await expect(page).toHaveURL(/\/app\/addons\/planner$/)
    await page.goto('/app/addons?manage=planner')
    await expect(page).toHaveURL(/\/app\/addons\/planner\?tab=updates$/)
    await expect(page.getByTestId('pane-remove')).toBeVisible()
    // No settings of its own: the old link to them lands on the person's setup.
    await page.goto('/app/addons?detail=planner&view=settings')
    await expect(page.getByTestId('addon-detail-tab-setup')).toHaveAttribute('aria-selected', 'true')
  })

  test('someone who is not an administrator has no tabs of the server', async ({ page }) => {
    await open(page, '/app/addons/planner?tab=updates', { user: MEMBER, stored: both })
    await expect(page.getByTestId('addon-detail-tab-overview')).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByTestId('addon-detail-tab-settings')).toHaveCount(0)
    await expect(page.getByTestId('addon-detail-tab-updates')).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Turn off' })).toHaveCount(0)
    await expect(page.getByTestId('overview-setup')).toContainText('Gardener')
    await page.getByTestId('addon-detail-tab-permissions').click()
    const you = page.getByTestId('permissions-you')
    await expect(you.locator('[data-permission="agents"]')).toHaveAttribute('data-on', 'true')
    await expect(you.locator('[data-permission="inbox"]')).toHaveAttribute('data-on', 'false')
    // What a person allows is changed on their setup, not here.
    await expect(you.getByRole('switch')).toHaveCount(0)
    await expect(page.getByTestId('permissions-server')).toHaveCount(0)
    await you.getByRole('button', { name: 'Change your setup' }).click()
    await expect(page).toHaveURL(/tab=setup$/)
  })

  test('an add-on that is not installed says so', async ({ page }) => {
    await open(page, '/app/addons/nothing-here')
    await expect(page.getByTestId('addon-detail-missing')).toContainText('nothing-here is not installed')
  })

  test('a setup that cannot be read says why and can be tried again', async ({ page }) => {
    await open(page, '/app/addons/planner?tab=setup', { failures: 1 })
    await expect(page.getByTestId('delegation-load-error')).toContainText('the store is busy')
    await page.getByTestId('delegation-load-error').getByRole('button').click()
    await expect(page.getByTestId('app-delegation')).toBeVisible()
  })

  test('without agents or connections the setup says where to make one', async ({ page }) => {
    await open(page, '/app/addons/planner?tab=setup', { agents: [] })
    await expect(page.getByRole('link', { name: 'New agent' })).toHaveAttribute('href', '/app/agents/new')
    await expect(page.getByRole('link', { name: 'New connection' })).toHaveAttribute('href', '/app/chats/connectors?tab=messaging')
  })

  test('what needs the person is listed, one way to fix each', async ({ page }) => {
    await open(page, '/app/addons/planner?tab=setup', {
      bindings: [{ id: 'b1', kind: 'telegram', name: 'My bot', enabled: false, notifyChat: true }],
      stored: { ...SAVED, binding: 'b1', delegatedAgents: [{ agent: 'ag1', agentTools: ['web_search'], reconfirm: true }] },
    })
    const needs = page.getByTestId('setup-attention')
    await expect(needs.locator('li')).toHaveCount(2)
    await expect(needs.locator('[data-kind="bindingOff"]')).toContainText('My bot is off')
    await expect(page.getByTestId('setup-needs-count')).toHaveText('2')
  })
})

test.describe('The tools of an agent', () => {
  const picker = async (page, agent = 'ag1', stored = both) => {
    const state = await open(page, `/app/addons/planner?tab=setup&tools=${agent}`, { stored })
    await expect(count(page)).toBeVisible()
    return state
  }

  test('are grouped by source, the add-on\'s own first and open', async ({ page }) => {
    await picker(page)
    const groups = page.getByTestId('tool-group')
    await expect(groups).toHaveCount(4)
    await expect(groups.first()).toContainText('From Garden Planner')
    await expect(groups.first()).toContainText('Reads every bed')
    await expect(page.getByTestId('delegation-tool-web_search')).toHaveCount(0)
    await groups.filter({ hasText: 'Web' }).first().getByRole('button', { name: /Show the tools/ }).click()
    await expect(page.getByTestId('delegation-tool-web_search')).toBeChecked()
    await expect(count(page)).toContainText('Ticked: 3 of 5')
    await expect(count(page)).toContainText('2 only read, 1 change things')
  })

  test('are found by search and filtered by what they do', async ({ page }) => {
    await picker(page)
    await page.getByTestId('tool-search').fill('forecast')
    await expect(page.getByTestId('delegation-tool-forecast')).toBeVisible()
    await expect(page.getByTestId('tool-group')).toHaveCount(1)
    await page.getByTestId('tool-search').fill('no such tool')
    await expect(page.getByText('No tool matches “no such tool”')).toBeVisible()
    await page.getByRole('button', { name: 'Clear search' }).click()
    await page.getByRole('group', { name: 'Filter by what a tool does' }).or(page.getByRole('radiogroup', { name: 'Filter by what a tool does' })).getByText('Change things').click()
    await expect(page.getByTestId('tool-group')).toHaveCount(2)
    await expect(page.getByTestId('delegation-tool-addon__planner__list_beds')).toHaveCount(0)
  })

  test('bulk ticks add reading tools only, and a group tick shows what it ticked', async ({ page }) => {
    const state = await picker(page, 'ag2')
    await page.getByTestId('tool-tick-reads').click()
    await expect(count(page)).toContainText('Ticked: 2 of 3')
    await expect(page.getByTestId('delegation-tool-addon__planner__add_task')).not.toBeChecked()
    await page.getByTestId('tool-untick-all').click()
    await expect(count(page)).toContainText('Ticked: 0 of 3')
    const own = page.getByTestId('tool-group').first()
    await own.getByRole('checkbox', { name: /Tick all tools shown/ }).check()
    await expect(page.getByTestId('delegation-tool-addon__planner__add_task')).toBeChecked()
    // Ticking sends nothing until Save.
    expect(state.writes).toEqual([])
  })

  test('copy the ticks of another agent for the same tools only', async ({ page }) => {
    const state = await picker(page, 'ag2')
    await page.getByTestId('tool-copy-ag1').click()
    await expect(count(page)).toContainText('Ticked: 3 of 3')
    await page.getByTestId('delegation-save').click()
    await expect.poll(() => state.writes.length).toBe(1)
    expect(state.writes[0].body.delegatedAgents[1].agentTools).toEqual(['addon__planner__add_task', 'addon__planner__list_beds', 'web_search'])
  })

  test('without details from the server show the name and do not guess the source', async ({ page }) => {
    await picker(page, 'ag2')
    const other = page.getByTestId('tool-group').filter({ hasText: 'Other tools' })
    await other.getByRole('button', { name: /Show the tools/ }).click()
    await expect(other).toContainText('web_search')
    await expect(other).not.toContainText('Built into LocalAI')
  })
})

test.describe('After an install', () => {
  const waiting = (page) => page.addInitScript(() => {
    if (!sessionStorage.getItem('seeded')) {
      sessionStorage.setItem('seeded', '1')
      sessionStorage.setItem('localai_addon_setup_prompt', JSON.stringify(['planner']))
    }
  })

  test('a prompt leads to the setup, and goes once it was seen', async ({ page }) => {
    await waiting(page)
    await open(page, '/app/addons')
    const prompt = page.getByTestId('setup-prompt')
    await expect(prompt).toContainText('Garden Planner is installed')
    await prompt.getByRole('link', { name: 'Set up Garden Planner' }).click()
    await expect(page).toHaveURL(/\/app\/addons\/planner\?tab=setup$/)
    await expect(page.getByTestId('app-delegation')).toBeVisible()
    await page.goto('/app/addons')
    await expect(page.locator('[data-testid="addon-tile"]')).toHaveCount(1)
    await expect(prompt).toHaveCount(0)
  })

  test('Later dismisses it and nothing is chosen', async ({ page }) => {
    await waiting(page)
    const state = await open(page, '/app/addons')
    await page.getByTestId('setup-prompt').getByRole('button', { name: 'Later' }).click()
    await expect(page.getByTestId('setup-prompt')).toHaveCount(0)
    expect(state.writes).toEqual([])
  })
})

test.describe('The default connections of an add-on', () => {
  const note = (page) => page.getByTestId('delegation-connections-default')
  const bindings = [{ id: 'b1', kind: 'telegram', name: 'My bot', enabled: true, notifyChat: true }]
  const setup = (page, options = {}) => open(page, '/app/addons/planner?tab=setup', { bindings, ...options, stored: { ...SAVED, binding: 'b1', ...options.stored } })

  test('are said to be the ones used unless the add-on chooses others', async ({ page }) => {
    await setup(page)
    await expect(note(page)).toHaveText('Your default connections are used unless something inside the add-on chooses others.')
  })

  test('name the resources that use them when the add-on has a word for them', async ({ page }) => {
    await setup(page, { stored: { resource: { noun: 'bed', nounPlural: 'beds' } } })
    await expect(note(page)).toHaveText('Your default connections are used for every bed that does not choose its own.')
  })

  test('are not mentioned for an add-on that sends no messages', async ({ page }) => {
    await setup(page, { delegable: ['agent.run', 'connector.actions'] })
    await expect(page.getByTestId('delegation-connection')).toBeVisible()
    await expect(note(page)).toHaveCount(0)
  })
})

test.describe('What an add-on uses by default', () => {
  const roles = [{ id: 'worker', title: 'Looks after the beds', required: true }]
  const two = [
    { id: 'b1', kind: 'telegram', name: 'My bot', enabled: true, notifyChat: true, notifyLabel: 'Garden chat' },
    { id: 'b2', kind: 'telegram', name: 'Team bot', enabled: true, notifyChat: true, notifyLabel: 'Staff room' },
  ]
  const bed = { noun: 'bed', nounPlural: 'beds' }
  const setup = (page, stored = {}, options = {}) => open(page, '/app/addons/planner?tab=setup', { bindings: two, ...options, stored: { ...SAVED, binding: 'b1', ...stored } })
  const warning = (page) => page.getByTestId('delegation-save-destination')
  const chip = (scope) => scope.getByTestId('default-chip')
  const connect = async (page, id) => {
    await page.getByTestId('delegation-binding').click()
    await page.getByTestId('connection-picker').locator(`input[value="${id}"]`).check()
    await page.getByTestId('connection-picker-add').click()
  }

  test('is marked Default on the connection and on the agents of the roles', async ({ page }) => {
    await setup(page, { roles, resource: bed, delegatedAgents: [{ agent: 'ag1', agentTools: [], roles: ['worker'] }, { agent: 'ag2', agentTools: [], roles: [] }] })
    const connection = chip(page.getByTestId('delegation-connection'))
    await expect(connection).toHaveText('Default')
    await expect(connection).toHaveAccessibleDescription('Your default connections are used for every bed that does not choose its own.')
    const agent = (id) => page.locator(`[data-testid="delegation-agent-block"][data-agent="${id}"]`)
    await expect(chip(agent('ag1'))).toHaveText('Default')
    await expect(chip(agent('ag1'))).toHaveAccessibleDescription('These agents are the defaults, used on every bed unless the bed chooses another.')
    await expect(agent('ag2')).toBeVisible()
    await expect(chip(agent('ag2'))).toHaveCount(0)
  })

  test('is not marked on a connection the add-on only uses when chosen', async ({ page }) => {
    const purposes = [{ id: 'results', title: 'Results' }]
    await setup(page, { notificationDestinations: true, purposes, connections: [{ binding: 'b1', purposes: ['results'], default: false }, { binding: 'b2', purposes: ['results'], default: true }] })
    await expect(chip(page.locator('[data-testid="delegation-connection"][data-binding="b2"]'))).toBeVisible()
    await expect(chip(page.locator('[data-testid="delegation-connection"][data-binding="b1"]'))).toHaveCount(0)
  })

  test('warns before a save that sends to another chat', async ({ page }) => {
    await setup(page)
    await expect(page.getByTestId('delegation-connection')).toBeVisible()
    await connect(page, 'b2')
    await expect(warning(page)).toHaveText('This add-on will send messages to Staff room on Team bot unless something inside it chooses another connection. Anyone in that chat can read them.')
    // Back to what is stored: nothing to warn of.
    await connect(page, 'b1')
    await expect(warning(page)).toHaveCount(0)
  })

  test('names the resources in that warning, also for a first connection', async ({ page }) => {
    await setup(page, { binding: '', resource: bed })
    await connect(page, 'b1')
    await expect(warning(page)).toHaveText('Every bed without its own choice will send messages to Garden chat on My bot. Anyone in that chat can read them.')
  })

  test('gives no warning for a change that leaves the destinations', async ({ page }) => {
    await setup(page, {}, { delegable: [...DELEGABLE, 'model.chat'] })
    await page.getByTestId('delegation-remove-connection').click()
    await expect(page.getByTestId('delegation-savebar')).toBeVisible()
    await expect(warning(page)).toHaveCount(0)
  })

  test('says what else a chat picked for notifications receives', async ({ page }) => {
    await page.route('**/api/chats/connectors/b3/notify', route => route.fulfill({ json: { choices: [{ chat: '42', name: 'Ada Example', source: 'paired' }] } }))
    await setup(page, { binding: 'b3' }, { bindings: [{ id: 'b3', kind: 'telegram', name: 'New bot', enabled: true, notifyChat: false }] })
    // No chat yet: nothing goes to this connection, so it is not marked.
    await expect(chip(page.getByTestId('delegation-connection'))).toHaveCount(0)
    const pick = page.getByTestId('notify-choice')
    await expect(pick.getByTestId('notify-destination')).toHaveText('This add-on will send messages to Ada Example (42) on New bot unless something inside it chooses another connection. Anyone in that chat can read them.')
    await expect(pick.getByTestId('notify-also')).toHaveText("What your triggers send to your LocalAI notifications also goes to this chat. An add-on's reminders come here only if you choose this connection for them.")
    // The words of the notice keep their room beside those of the choice.
    const words = await page.getByTestId('setup-attention').locator('.ui-callout__text').boundingBox()
    expect(words.width).toBeGreaterThan(200)
  })
})

test.describe('Agents without a role', () => {
  const roles = [{ id: 'worker', title: 'Looks after the beds', required: true }]
  const three = [...AGENTS, { id: 'ag3', name: 'Planner two' }]
  const held = { agent: 'ag1', agentTools: ['web_search'], roles: ['worker'] }
  const setup = (page, stored) => open(page, '/app/addons/planner?tab=setup', { agents: three, stored: { ...SAVED, roles, ...stored } })
  const others = (page) => page.getByTestId('delegation-others')
  const card = (page, agent) => others(page).locator(`[data-testid="delegation-agent-block"][data-agent="${agent}"]`)
  const sent = async (page, state) => {
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect.poll(() => state.writes.length).toBe(1)
    return state.writes[0].body.delegatedAgents
  }

  test('can be added beside the roles, with their own tools, and take no role', async ({ page }) => {
    const state = await setup(page, { delegatedAgents: [held] })
    await expect(others(page)).toContainText('Other agents the add-on can use')
    await page.getByTestId('delegation-add-other').click()
    await others(page).getByTestId('delegation-agent').selectOption('ag2')
    await expect(card(page, 'ag2')).toContainText('No role')
    await expect(card(page, 'ag2').getByTestId('delegation-tools')).toBeEnabled()
    await expect(page.getByTestId('delegation-roles').getByTestId('delegation-agent-block')).toHaveCount(1)
    const agents = await sent(page, state)
    expect(agents.map(a => [a.agent, a.roles])).toEqual([['ag1', ['worker']], ['ag2', []]])
  })

  test('are open to the add-on, and only the role agents are the defaults', async ({ page }) => {
    await setup(page, { delegatedAgents: [held] })
    await expect(page.getByTestId('delegation-roles-default')).toHaveText('These agents are the defaults, used unless something inside the add-on chooses another.')
    await expect(others(page)).toContainText('They are not defaults. The add-on can use any of them.')
  })

  const beds = { noun: 'bed', nounPlural: 'beds', nouns: { de: { noun: 'Beet', nounPlural: 'Beete' } } }

  test('name the resources of an add-on that has a word for them', async ({ page }) => {
    await setup(page, { delegatedAgents: [held], resource: beds })
    await expect(page.getByTestId('delegation-roles-default')).toHaveText('These agents are the defaults, used on every bed unless the bed chooses another.')
  })

  test('name the resources in the language of the page, else mark the English word', async ({ page }) => {
    await page.addInitScript(() => localStorage.setItem('localai-language', 'de'))
    await setup(page, { delegatedAgents: [held], resource: beds })
    await expect(page.getByTestId('delegation-roles-default')).toContainText('für alle Beete')
    await page.addInitScript(() => localStorage.setItem('localai-language', 'it'))
    await page.reload()
    const note = page.getByTestId('delegation-roles-default')
    await expect(note).toContainText('per ogni bed')
    await expect(note.locator('[lang="en"]')).toHaveText('bed')
  })

  test('are removed like any other agent', async ({ page }) => {
    const state = await setup(page, { delegatedAgents: [held, { agent: 'ag2', agentTools: [], roles: [] }] })
    await card(page, 'ag2').getByRole('button', { name: /Reporter/ }).last().click()
    await page.getByTestId('delegation-remove-agent').click()
    await expect(card(page, 'ag2')).toHaveCount(0)
    const agents = await sent(page, state)
    expect(agents.map(a => a.agent)).toEqual(['ag1'])
  })

  test('stay after a role given to them is taken away, and an agent added for a role goes', async ({ page }) => {
    await setup(page, { delegatedAgents: [{ agent: 'ag2', agentTools: [], roles: [] }] })
    const menu = (agent) => page.locator(`[data-testid="delegation-agent-block"][data-agent="${agent}"]`).getByRole('button', { name: /Reporter|Gardener/ }).last()
    await menu('ag2').click()
    await page.getByTestId('delegation-give-role-worker').click()
    await expect(page.getByTestId('delegation-roles').locator('[data-agent="ag2"]')).toBeVisible()
    await menu('ag2').click()
    await page.getByTestId('delegation-take-role-worker').click()
    await expect(card(page, 'ag2')).toBeVisible()
    await expect(page.getByTestId('delegation-empty-role')).toBeVisible()

    await page.getByTestId('delegation-empty-role').getByRole('button').click()
    await page.getByTestId('delegation-role-agent').selectOption('ag1')
    await menu('ag1').click()
    await page.getByTestId('delegation-take-role-worker').click()
    await expect(page.locator('[data-testid="delegation-agent-block"][data-agent="ag1"]')).toHaveCount(0)
  })

  test('are not offered to an add-on that may use one agent', async ({ page }) => {
    await setup(page, { delegatedAgents: [held], severalAgents: false })
    await expect(page.getByTestId('delegation-roles')).toBeVisible()
    await expect(others(page)).toHaveCount(0)
  })
})
