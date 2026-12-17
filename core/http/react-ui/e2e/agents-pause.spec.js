import { test, expect } from './coverage-fixtures.js'
import { installAgents, AGENTS } from './agents-fixtures.js'

// Pause and resume of a saved agent, with the saved-agents API stubbed.

const paused = () => AGENTS.map(a => (a.id === 'a2' ? { ...a, paused: true } : a))
const rowOf = (page, name) => page.locator(`[data-agent="${name}"]`)

test.describe('A paused agent', () => {
  test('the list pauses and resumes an agent from its menu', async ({ page }) => {
    const s = await installAgents(page)
    await page.goto('/app/agents')
    const row = rowOf(page, 'code-reviewer')
    await expect(row.getByTestId('agent-paused-badge')).toHaveCount(0)

    await row.getByRole('button', { name: 'More actions for code-reviewer' }).click()
    await page.getByRole('menuitem', { name: 'Pause' }).click()
    await expect(row.getByTestId('agent-paused-badge')).toHaveText('Paused')
    await expect(row.getByRole('button', { name: 'Chat' })).toBeDisabled()
    expect(s.calls.some(c => c.method === 'POST' && c.url === '/api/chats/agents/a2/pause')).toBe(true)

    await row.getByRole('button', { name: 'More actions for code-reviewer' }).click()
    await page.getByRole('menuitem', { name: 'Resume' }).click()
    await expect(row.getByTestId('agent-paused-badge')).toHaveCount(0)
    await expect(row.getByRole('button', { name: 'Chat' })).toBeEnabled()
  })

  test('the page of an agent says it is paused and resumes it', async ({ page }) => {
    await installAgents(page, { agents: paused() })
    await page.goto('/app/agents/a2')
    await expect(page.getByTestId('agent-paused-badge')).toBeVisible()
    await expect(page.getByTestId('agent-user-paused')).toContainText('No new run of it starts')
    await expect(page.getByTestId('agent-chat')).toBeDisabled()

    await page.getByTestId('agent-pause-toggle').click()
    await expect(page.getByTestId('agent-paused-badge')).toHaveCount(0)
    await expect(page.getByTestId('agent-chat')).toBeEnabled()
    await expect(page.getByTestId('agent-pause-toggle')).toHaveText('Pause')
  })

  test('the composer of its chat takes no message and says why', async ({ page }) => {
    await installAgents(page, { agents: paused() })
    await page.goto('/app/agents')
    await rowOf(page, 'research-assistant').getByRole('button', { name: 'Chat' }).click()
    await expect(page.getByTestId('chat-input')).toBeEnabled()
    await expect(page.getByTestId('composer-blocked')).toHaveCount(0)

    await page.getByTestId('chat-agent-picker').click()
    await page.getByRole('option', { name: /code-reviewer/ }).click()
    await expect(page.getByTestId('composer-blocked')).toHaveText('code-reviewer is paused, so it takes no new messages.')
    await expect(page.getByTestId('chat-input')).toBeDisabled()
    await expect(page.getByTestId('chat-send')).toBeDisabled()
  })
})
