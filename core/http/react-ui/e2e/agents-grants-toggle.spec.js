import { readFileSync } from 'node:fs'
import { test, expect } from './coverage-fixtures.js'
import { installAgents, AGENTS, DRAFT_TOOLS, GRANTS as ALL } from './agents-fixtures.js'

// t2290d29: every grant switch of the agent form must flip when clicked, keep
// its state while the form is open, and show the saved state when the agent is
// opened again. Run once with the built-in groups on the page (the grants sit
// under them) and once without (every grant is in "Other permissions").

// The switch names are the English titles of the locale, as the page shows them.
const TITLES = JSON.parse(readFileSync(new URL('../public/locales/en/chats.json', import.meta.url), 'utf8')).tools.grant
const EXTRA = [
  { name: 'history.read', title: 'Read your earlier chats', description: '', sensitive: false },
  { name: 'project.memory.write', title: 'Remember in project memory', description: '', sensitive: false },
]
// saved_agents is the switch of its group, not a grant row.
const GRANTS = [...ALL.filter(g => g.name !== 'saved_agents'), ...EXTRA]
  .map(g => ({ ...g, title: TITLES[g.name.replace(/\./g, '_')]?.title || g.title }))

const switchOf = (page, title) => page.getByTestId('agent-tools-panel').getByRole('switch', { name: title, exact: true })

for (const [label, withGroups] of [['with the built-in groups', true], ['without the built-in groups (Other permissions)', false]]) {
  test(`grant switches flip, save and show the saved state ${label}`, async ({ page }) => {
    const s = await installAgents(page, { agents: [{ ...AGENTS[1], builtins: [] }] })
    await page.route('**/api/chats/agents/builtin-grants', route => route.fulfill({ json: { grants: GRANTS } }))
    if (!withGroups) {
      await page.route('**/api/chats/draft/tools*', route => route.fulfill({ json: { ...DRAFT_TOOLS, builtins: [], servers: [], off: [], connectors: [] } }))
    }
    const open = async () => {
      await page.goto('/app/agents/a2/edit')
      await expect(page.getByTestId('agent-edit')).toBeVisible()
      // Each grant is listed once, wherever it sits.
      for (const g of GRANTS) await expect(switchOf(page, g.title), `${g.name} is listed once`).toHaveCount(1)
    }
    await open()
    for (const g of GRANTS) {
      const sw = switchOf(page, g.title)
      await expect(sw, `${g.name} starts off`).toHaveAttribute('aria-checked', 'false')
      await sw.click()
      await expect(sw, `${g.name} turns on`).toHaveAttribute('aria-checked', 'true')
    }
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect.poll(() => s.calls.find(c => c.method === 'PUT')?.body.builtins.slice().sort()).toEqual(GRANTS.map(g => g.name).sort())
    await open()
    for (const g of GRANTS) await expect(switchOf(page, g.title), `${g.name} is on after reload`).toHaveAttribute('aria-checked', 'true')
    for (const g of GRANTS) {
      await switchOf(page, g.title).click()
      await expect(switchOf(page, g.title), `${g.name} turns off`).toHaveAttribute('aria-checked', 'false')
    }
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect.poll(() => s.calls.filter(c => c.method === 'PUT').length).toBe(2)
    expect(s.calls.filter(c => c.method === 'PUT')[1].body.builtins).toEqual([])
  })
}
