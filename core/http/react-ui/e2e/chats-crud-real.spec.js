import { test, expect } from './coverage-fixtures.js'
import { offerMockModel, watchProblems } from './journey-fixtures.js'

// Create, edit and delete of skills, agents, triggers and connector bindings
// through the pages, against the real test server and its real stores. After
// each step the spec reads the API, so a form that only looks saved fails.

// The random part keeps two runs of a spec at the same moment (repeat-each, or
// two workers on one server) from sharing a name.
const unique = (p) => `${p}-${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`

async function confirmDelete(page) {
  await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
}

const json = async (page, path) => (await page.request.get(path)).json()

test.describe('Skills, agents, triggers and connectors against the real server', () => {
  test('a personal skill is created, edited and deleted', async ({ page }) => {
    const watch = watchProblems(page, { ignore: [/notifications\/events/] })
    const name = unique('skill')
    await page.goto('/app/skills')
    test.skip(await page.getByTestId('files-off').isVisible(), 'files are off on this server build')

    await page.goto('/app/skills/new')
    await page.getByLabel(/^Name/).fill(name)
    await page.getByLabel(/^Description/).fill('Check things')
    await page.getByLabel('Skill content (markdown)').fill('Read first.')
    await page.getByRole('button', { name: 'Create skill' }).click()
    await expect(page).toHaveURL(/\/app\/skills$/)
    await expect(page.getByTestId(`skill-row-${name}`)).toBeVisible()

    let stored = await json(page, '/api/chats/skills')
    expect(stored.skills.find(s => s.name === name)?.layer).toBe('personal')

    await page.getByTestId(`skill-row-${name}`).click()
    await page.getByTestId('skill-pane').getByRole('button', { name: 'Edit' }).click()
    await expect(page).toHaveURL(new RegExp(`/app/skills/edit/personal/${name}$`))
    await page.getByLabel(/^Description/).fill('Check things twice')
    await page.getByRole('button', { name: /^Save/ }).click()
    await expect.poll(async () => (await json(page, '/api/chats/skills')).skills.find(s => s.name === name)?.description).toBe('Check things twice')

    await page.goto('/app/skills')
    await page.getByTestId(`skill-row-${name}`).click()
    await page.getByRole('button', { name: 'Delete' }).click()
    await confirmDelete(page)
    await expect(page.getByTestId(`skill-row-${name}`)).toHaveCount(0)
    stored = await json(page, '/api/chats/skills')
    expect(stored.skills.some(s => s.name === name)).toBe(false)
    expect(watch.problems()).toEqual([])
  })

  test('an agent is created, edited, used to start a chat, and deleted', async ({ page }) => {
    // Four page loads, the wizard, two edits and a chat take about 7 s on an
    // idle machine and 17 s with eight workers busy. The coverage run on a CI
    // runner went past the default 30 s, at a different step each time.
    test.setTimeout(60_000)
    const name = unique('agent')
    await offerMockModel(page)
    // The delete at the end waits out an 8 second Undo window. The page clock
    // runs by itself until then and is moved past the window with fastForward,
    // so the test does not spend those seconds of its 30 s budget.
    await page.clock.install()
    // The new-agent wizard asks for a name and instructions, then the optional
    // steps; the description is part of the editor, so it is set there.
    await page.goto('/app/agents/new')
    await page.getByLabel('Name', { exact: false }).first().fill(name)
    await page.getByLabel('Instructions', { exact: false }).first().fill('Be brief.')
    for (let i = 0; i < 3; i++) await page.getByTestId('wizard-next').click()
    await page.getByTestId('wizard-create').click()
    await expect(page).toHaveURL(/\/app\/agents\/[^/]+$/)

    const saved = (await json(page, '/api/chats/agents')).agents.find(a => a.name === name)
    expect(saved.instructions).toBe('Be brief.')
    expect(saved.addons).toEqual([])

    await page.goto(`/app/agents/${saved.id}/edit`)
    await page.getByLabel('Description').fill('Reviews text')
    await page.getByRole('button', { name: 'Save Changes' }).first().click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    const row = page.locator(`[data-agent="${name}"]`)
    await expect(row).toBeVisible()
    await expect(row).toContainText('Reviews text')
    expect((await json(page, `/api/chats/agents/${saved.id}`)).description).toBe('Reviews text')

    await page.goto(`/app/agents/${saved.id}/edit`)
    await page.getByLabel('Description').fill('Reviews text, briefly')
    await page.getByRole('button', { name: 'Save Changes' }).first().click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    await expect(row).toContainText('briefly')
    expect((await json(page, `/api/chats/agents/${saved.id}`)).description).toBe('Reviews text, briefly')

    // The agent is offered on the new chat page and a chat with it keeps the link.
    await row.getByRole('button', { name: 'Chat' }).click()
    await expect(page).toHaveURL(/\/app\/chats/)
    await expect(page.getByTestId('chat-agent-picker')).toContainText(name)

    await page.goto('/app/agents')
    await row.getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    // No question: the row goes at once and the delete is sent when the
    // Undo window (8 s) closes.
    await expect(row).toHaveCount(0)
    await page.clock.fastForward(8_500)
    await expect.poll(async () => (await json(page, '/api/chats/agents')).agents.some(a => a.id === saved.id), { timeout: 15_000 }).toBe(false)
  })

  test('a trigger is created on a schedule, is switched off and deleted', async ({ page }) => {
    const name = unique('trigger')
    await offerMockModel(page)
    await page.goto('/app/automations/new')
    await page.getByTestId('au-choice-schedule').click()
    await expect(page.getByTestId('au-next')).toContainText('Next:')
    await page.getByLabel('What should it do?').fill('Say hello')
    await page.getByLabel('Name', { exact: true }).fill(name)
    await page.getByTestId('au-save').click()
    await expect(page).toHaveURL(/\/app\/automations\/[^/]+$/)

    const saved = (await json(page, '/api/chats/triggers')).triggers.find(t => t.name === name)
    expect(saved.enabled).toBe(true)
    expect(saved.prompt).toBe('Say hello')

    await page.goto(`/app/automations/${saved.id}`)
    await expect(page.getByTestId('au-editor-name')).toHaveText(name)
    await page.getByTestId('au-editor-switch').click()
    await expect.poll(async () => (await json(page, `/api/chats/triggers/${saved.id}`)).enabled).toBe(false)

    await page.getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await confirmDelete(page)
    await expect.poll(async () => (await page.request.get(`/api/chats/triggers/${saved.id}`)).status()).toBe(404)
  })
})

test.describe('Connector bindings against the real server', () => {
  // A binding is made for a kind that a running add-on serves. The test server
  // runs none, so the server refuses the binding and says so; listing, switching
  // and token handling of a binding are covered by the add-on specs.
  test('a binding for a kind no add-on serves is refused, and nothing is stored or leaked', async ({ page }) => {
    const name = unique('bot')
    const made = await page.request.post('/api/chats/agents', { data: { name: `${name}-agent`, model: 'mock-model', instructions: 'x' } })
    expect(made.ok()).toBe(true)
    const agent = await made.json()
    const before = await (await page.request.get('/api/chats/connectors')).json()
    const bound = await page.request.post('/api/chats/connectors', { data: { kind: 'telegram', name, token: '123456:SECRET-TOKEN-VALUE', agent_id: agent.id, enabled: false } })
    expect(bound.status()).toBe(400)
    const body = await bound.text()
    expect(body).toContain('no installed add-on serves the kind')
    expect(body).not.toContain('SECRET-TOKEN-VALUE')
    const text = await (await page.request.get('/api/chats/connectors')).text()
    expect(text).not.toContain(name)
    expect(text).not.toContain('SECRET-TOKEN-VALUE')
    expect(JSON.stringify(before)).not.toContain(name)
    await page.request.delete(`/api/chats/agents/${agent.id}`)
  })
})
