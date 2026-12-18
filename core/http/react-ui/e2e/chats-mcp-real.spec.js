import { test, expect } from './coverage-fixtures.js'
import { startMcpFixture } from './mcp-fixture.js'
import { openNewChat, startChat, transcript, watchProblems, b64 } from './journey-fixtures.js'

// MCP connectors against the real test server and a real MCP server over HTTP
// (e2e/mcp-fixture.js): the connector form, the connection test, the private
// address rule of the settings, the tools panel and an MCP App page shown live
// under its tool line. The server is the one thing outside LocalAI.

test.describe.configure({ mode: 'serial' })

let mcp
let allowedBefore

test.beforeAll(async () => {
  mcp = await startMcpFixture()
})
test.afterAll(async () => { await mcp?.close() })

async function setAllowPrivate(request, on) {
  const r = await request.post('/api/settings', { data: { mcp_connectors_allow_private: on } })
  expect(r.ok()).toBe(true)
}

// Adds a connector in the sheet. Save comes before the test, so the sheet
// shows the test of what was saved; Keep it off closes it.
async function addConnector(page, name, url) {
  await page.goto('/app/mcp-connectors')
  await page.getByTestId('mcp-add').first().click()
  const sheet = page.getByTestId('mcp-sheet')
  await sheet.getByLabel('Name', { exact: true }).fill(name)
  await sheet.getByLabel('Address').fill(url)
  await sheet.getByTestId('mcp-save').click()
  return sheet
}

test('a connector on a private address is refused until an administrator allows it, then connects', async ({ page, request }) => {
  allowedBefore = (await (await request.get('/api/settings')).json())?.mcp_connectors_allow_private
  await setAllowPrivate(request, false)
  const name = `blocked-${Date.now().toString(36)}`
  const sheet = await addConnector(page, name, mcp.url)
  await expect(sheet.getByTestId('mcp-sheet-fail')).toContainText(/private|internal/i)
  await sheet.getByTestId('mcp-sheet-keep-off').click()
  const row = page.getByTestId('mcp-row').filter({ hasText: name })
  await expect(row).toBeVisible()

  await setAllowPrivate(request, true)
  await row.locator('.ao-tile__open').click()
  const pane = page.getByTestId('mcp-details')
  await pane.getByTestId('mcp-details-test').click()
  await expect(pane).toContainText('Connected')
  await expect(pane.getByTestId('mcp-tools')).toContainText('echo')

  await pane.getByTestId('mcp-details-remove').click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Remove' }).click()
  await expect(row).toHaveCount(0)
})

test('an enabled connector is in the tools panel, its app shows live under the tool line, and a switch takes it away', async ({ page, request }) => {
  await setAllowPrivate(request, true)
  const watch = watchProblems(page, { ignore: [/notifications\/events/] })
  const name = `clock-${Date.now().toString(36)}`
  const created = await request.post('/api/chats/mcp-connectors', { data: { name, transport: 'http', url: mcp.url, enabled: true } })
  expect(created.ok()).toBe(true)
  const connector = await created.json()

  await startChat(page, `what time ADDON_TOOL_CALL:get-time:${b64({})}`)
  await expect(transcript(page).getByText(/get-time/).first()).toBeVisible({ timeout: 20_000 })
  const frame = page.getByTestId('chat-app').locator('iframe').first()
  await expect(frame).toBeVisible({ timeout: 20_000 })
  await expect(frame).toHaveAttribute('sandbox', 'allow-scripts')

  const panel = page.getByTestId('chat-tools')
  await panel.getByTestId('chat-tools-button').click()
  const sw = panel.getByRole('switch', { name: new RegExp(name) })
  await expect(sw).toBeChecked()
  const chatId = page.url().split('/').pop()
  await sw.uncheck()
  await expect.poll(async () => (await (await request.get(`/api/chats/${chatId}/tools`)).json()).off).toContain(`connector:${connector.id}`)
  // The server refuses the app page of a connector the chat switched off.
  const refused = await request.get(`/api/chats/${chatId}/mcp-apps/resource?server=connector:${connector.id}&uri=ui://clock/app.html`)
  expect(refused.status()).toBe(403)

  await request.delete(`/api/chats/mcp-connectors/${connector.id}`)
  expect(watch.problems().filter(p => !/403/.test(p))).toEqual([])
})

// A tool name that two connectors share is offered under each connector's name
// ("<connector>__<tool>"), so neither hides the other and the model can call both.
test('two connectors that offer a tool of the same name still let the model call it', async ({ page, request }) => {
  await setAllowPrivate(request, true)
  const ids = []
  for (const n of ['one', 'two']) {
    const r = await request.post('/api/chats/mcp-connectors', { data: { name: `dup-${n}`, transport: 'http', url: mcp.url, enabled: true } })
    ids.push((await r.json()).id)
  }
  try {
    const id = await startChat(page, `what time ADDON_TOOL_CALL:dup-two__get-time:${b64({})}`)
    await expect(page.getByTestId('chat-app').locator('iframe').first()).toBeVisible({ timeout: 20_000 })
    const lines = (await (await request.get(`/api/chats/${id}/messages`)).json()).messages
    const call = lines.find(m => m.role === 'tool' && m.text.startsWith('dup-two__get-time'))
    expect(call?.app?.server).toBe(`connector:${ids[1]}`)
  } finally {
    for (const id of ids) await request.delete(`/api/chats/mcp-connectors/${id}`)
  }
})

// A connector marked agents only is for saved agents: every form that builds
// an agent's list offers it by name, and a chat with no agent does not. Two
// tests, because one with every page load of both does not fit the time of a
// test on a slow runner.
async function addAgentsOnlyPair(request) {
  await setAllowPrivate(request, true)
  const stamp = Date.now().toString(36)
  const add = async (name, agentsOnly) => {
    const r = await request.post('/api/chats/mcp-connectors', { data: { name, transport: 'http', url: mcp.url, enabled: true, agents_only: agentsOnly } })
    expect(r.ok()).toBe(true)
    return (await r.json()).id
  }
  const ledger = `ledger-${stamp}`
  const shared = `shared-${stamp}`
  const ledgerId = await add(ledger, true)
  const sharedId = await add(shared, false)
  const remove = async () => {
    await request.delete(`/api/chats/mcp-connectors/${ledgerId}`)
    await request.delete(`/api/chats/mcp-connectors/${sharedId}`)
  }
  return { stamp, ledger, shared, ledgerId, sharedId, remove }
}

const agentSwitch = (page, name) => page.getByTestId('agent-mcp-picker').getByRole('switch', { name, exact: true })

test('a connector for agents only is not offered in a new chat, or in a project that does not list it', async ({ page, request }) => {
  const pair = await addAgentsOnlyPair(request)
  let projectId
  try {
    // A chat with no agent: the composer of a new chat.
    await openNewChat(page)
    const panel = page.getByTestId('chat-tools')
    await panel.getByTestId('chat-tools-button').click()
    await expect(panel.getByRole('switch', { name: new RegExp(pair.shared) })).toBeVisible()
    await expect(panel.getByRole('switch', { name: new RegExp(pair.ledger) })).toHaveCount(0)

    // A project with a list of connectors still limits its agents.
    const made = await request.post('/api/chats/projects', { data: { name: `books-${pair.stamp}`, defaults: { connectors: [pair.sharedId] } } })
    expect(made.ok()).toBe(true)
    projectId = (await made.json()).id
    await page.goto(`/app/agents/new?project=${projectId}`)
    await expect(agentSwitch(page, pair.shared)).toBeVisible()
    await expect(agentSwitch(page, pair.ledger)).toHaveCount(0)
  } finally {
    if (projectId) await request.delete(`/api/chats/projects/${projectId}`)
    await pair.remove()
  }
})

test('a connector for agents only can be given to an agent and taken away', async ({ page, request }) => {
  const pair = await addAgentsOnlyPair(request)
  const sw = agentSwitch(page, pair.ledger)
  let agentId
  const stored = async () => (await (await request.get(`/api/chats/agents/${agentId}`)).json()).mcp_servers || []
  try {
    // The wizard.
    await page.goto('/app/agents/new')
    await page.getByLabel('Name', { exact: false }).first().fill(`books-${pair.stamp}`)
    await page.getByLabel('Instructions', { exact: false }).first().fill('Keep the books.')
    await page.getByTestId('wizard-next').click()
    await page.getByTestId('wizard-fine').locator('summary').first().click()
    await expect(sw).not.toBeChecked()
    await sw.click()
    await expect(sw).toBeChecked()
    await page.getByTestId('wizard-next').click()
    await page.getByTestId('wizard-next').click()
    await page.getByTestId('wizard-create').click()
    await expect(page).toHaveURL(/\/app\/agents\/(?!new)[^/]+$/)
    agentId = page.url().split('/').pop()
    expect(await stored()).toEqual([`connector:${pair.ledgerId}`])

    // The edit page names it, and switches it off.
    await page.goto(`/app/agents/${agentId}/edit`)
    await expect(sw).toBeChecked()
    await sw.click()
    await expect(sw).not.toBeChecked()
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect.poll(stored).toEqual([])
  } finally {
    if (agentId) await request.delete(`/api/chats/agents/${agentId}`)
    await pair.remove()
  }
})

test.afterAll(async ({ request }) => {
  if (allowedBefore !== undefined) await setAllowPrivate(request, Boolean(allowedBefore))
})
