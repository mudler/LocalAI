import { test, expect } from './coverage-fixtures.js'
import { installAgents, AGENTS } from './agents-fixtures.js'

// Adding a collection to an agent from the Knowledge page replaces the whole
// agent. The network and the sandbox profile of its commands must be sent back
// as they were, or the server resets them to off and to the default.

test('adding a collection to an agent keeps its network and sandbox profile', async ({ page }) => {
  const agent = { ...AGENTS[0], collections: ['handbook'], network: 'registries', sandbox_profile: 'office' }
  const s = await installAgents(page, { agents: [agent], collections: ['handbook', 'notes'] })
  await page.route(/\/api\/collections\/[^/]+\/entries(\?.*)?$/, r => r.fulfill({ json: { entries: [], count: 0 } }))
  await page.route(/\/api\/collections\/[^/]+\/sources(\?.*)?$/, r => r.fulfill({ json: { sources: [], count: 0 } }))
  await page.goto('/app/collections/notes')
  await page.getByTestId('add-to-button').first().click()
  await page.getByTestId(`add-to-${agent.name}`).getByRole('button').click()
  await expect.poll(() => s.calls.find(c => c.method === 'PUT')?.body).toMatchObject({
    collections: ['handbook', 'notes'], network: 'registries', sandbox_profile: 'office',
  })
})
