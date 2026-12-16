import { test, expect } from './coverage-fixtures.js'
import { installAgents } from './agents-fixtures.js'

// An agent as a step of automations: what it takes and gives, the
// automations that use it, and a delete that asks while they do.

const USED = [
  { kind: 'workflow', id: 'w1', name: 'Room briefs', trigger_id: 't3' },
  { kind: 'workflow', id: 'w2', name: 'Weekly digest' },
  { kind: 'trigger', id: 't1', name: 'Morning digest', trigger_id: 't1' },
]

async function install(page, used = USED) {
  const s = await installAgents(page)
  await page.route(/\/api\/chats\/agents\/[^/]+\/automations$/, (route) => route.fulfill({ json: { automations: used } }))
  return s
}

test.describe('An agent in automations', () => {
  test('the agent page lists the automations with a step of it', async ({ page }) => {
    await install(page)
    await page.goto('/app/agents/a1')
    const used = page.getByTestId('agent-used-by')
    await expect(used.getByTestId('agent-used-by-item')).toHaveCount(2)
    await expect(used.getByRole('link', { name: /Room briefs/ })).toHaveAttribute('href', '/app/automations/t3')
    await expect(used.getByRole('link', { name: /Weekly digest/ })).toHaveAttribute('href', '/app/automations/workflows/w2')
  })

  test('an agent that no automation uses says so', async ({ page }) => {
    await install(page, [])
    await page.goto('/app/agents/a1')
    await expect(page.getByTestId('agent-used-by')).toContainText('No automation has a step of this agent.')
  })

  test('a list that fails to load does not say that no automation uses the agent', async ({ page }) => {
    await installAgents(page)
    let asked = false
    await page.route(/\/api\/chats\/agents\/[^/]+\/automations$/, (route) => { asked = true; return route.fulfill({ status: 500, json: { error: 'down' } }) })
    await page.goto('/app/agents/a1')
    await expect.poll(() => asked).toBe(true)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await expect(page.getByTestId('agent-used-by')).toHaveCount(0)
  })

  test('deleting an agent that automations use lists them and asks; Cancel keeps it', async ({ page }) => {
    const s = await install(page)
    await page.clock.install()
    await page.goto('/app/agents/a2')
    await page.getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    const dialog = page.getByTestId('agent-delete-in-use')
    await expect(dialog).toContainText('These 3 automations use the agent')
    await expect(dialog.getByRole('link', { name: 'Room briefs' })).toBeVisible()
    await page.getByRole('button', { name: 'Cancel' }).click()
    await expect(page).toHaveURL(/\/app\/agents\/a2$/)

    await page.getByRole('button', { name: /More actions/ }).click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('button', { name: 'Delete anyway' }).click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    await expect(page.getByTestId('agent-undo-toast')).toBeVisible()
    await page.clock.runFor(9000)
    await expect.poll(() => s.calls.find(c => c.method === 'DELETE')).toMatchObject({ url: '/api/chats/agents/a2', search: '?force=true' })
  })

  test('the edit page sets what the agent takes and gives as a step', async ({ page }) => {
    const s = await install(page, [])
    await page.goto('/app/agents/a2/edit')
    const takes = page.getByTestId('agent-takes')
    await takes.getByTestId('agent-takes-add').click()
    await takes.getByTestId('agent-takes-name').fill('topic.name')
    await expect(takes.getByTestId('agent-takes-name')).toHaveValue('topic_name')
    const gives = page.getByTestId('agent-gives')
    await gives.getByTestId('agent-gives-add').click()
    await gives.getByTestId('agent-gives-name').fill('score')
    await gives.getByTestId('agent-gives-type').selectOption('number')
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect.poll(() => s.calls.find(c => c.method === 'PUT')?.body).toMatchObject({
      takes: [{ path: 'topic_name', type: 'text' }],
      gives: [{ path: 'score', type: 'number' }],
    })
  })
})
