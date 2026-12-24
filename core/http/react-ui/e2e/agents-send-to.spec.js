import { test, expect } from './coverage-fixtures.js'
import { installAgents, AGENTS, TRIGGERS } from './agents-fixtures.js'
import { DESTINATIONS, installWorkflows } from './workflows-fixtures.js'

// "Can send to" of the agent editor, and the switch "May send during
// automations" there and in the automation editor, with the API stubbed.

const BINDINGS = [
  {
    id: 'k1', name: 'Team chat', kind: 'slack', addon: 'slack', agent_id: 'a1', enabled: true, caps: [],
    channels: [{ id: 'C1', label: '#rooms', approved: true }, { id: 'C2', label: '#general', approved: true }, { id: 'C3', label: '#draft', approved: false }],
  },
]
const AGENT = { ...AGENTS[1], builtins: ['memory.write'] }
const SHOTS = process.env.SHOTS_DIR

test.describe('Can send to', () => {
  // The pictures of SHOTS_DIR are taken in the light theme.
  if (SHOTS) test.beforeEach(({ page }) => page.addInitScript(() => localStorage.setItem('localai-theme', 'light')))

  test('lists destinations, marks the unusable ones, and never turns on sending by itself', async ({ page }) => {
    const s = await installAgents(page, { agents: [{ ...AGENT, send_to: [{ connection: 'k1', channel: 'C3' }, { connection: 'gone', channel: 'C9' }] }], bindings: BINDINGS })
    await page.goto('/app/agents/a2/edit')
    const box = page.getByTestId('agent-send-to')
    await expect(box.getByTestId('agent-send-to-problem')).toHaveText(['The place was removed, or the bot may no longer post there.', 'The connection is gone.'])
    await box.getByTestId('agent-send-to-add').selectOption(JSON.stringify(['k1', 'C1']))
    await expect(box.getByTestId('agent-send-to-row')).toHaveCount(3)
    await expect(box.getByRole('switch', { name: 'May send during automations' })).not.toBeChecked()
    await box.getByTestId('agent-send-to-remove').first().click()
    if (SHOTS) await box.screenshot({ path: `${SHOTS}/agent-can-send-to.png` })
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    const put = s.calls.find(c => c.method === 'PUT')
    expect(put.body.send_to).toEqual([{ connection: 'gone', channel: 'C9' }, { connection: 'k1', channel: 'C1' }])
    expect(put.body.builtins).toEqual(['memory.write'])
  })

  test('the switch of the agent is its act.send grant', async ({ page }) => {
    const s = await installAgents(page, { agents: [AGENT], bindings: BINDINGS })
    await page.goto('/app/agents/a2/edit')
    await page.getByTestId('agent-may-send').click()
    await page.getByRole('button', { name: 'Save changes' }).first().click()
    await expect(page).toHaveURL(/\/app\/agents$/)
    const put = s.calls.find(c => c.method === 'PUT')
    expect(put.body.builtins).toEqual(['memory.write', 'act.send'])
    expect(put.body.send_to).toBeUndefined()
  })

  test('the automation editor says when the agent does not allow sending, and fixes it', async ({ page }) => {
    const agent = { ...AGENTS[0], builtins: ['memory.write'] }
    const s = await installAgents(page, { agents: [agent], triggers: TRIGGERS, destinations: DESTINATIONS })
    await installWorkflows(page, s)
    await page.goto('/app/automations/t1')
    await page.getByTestId('au-node-do').click()
    const box = page.getByTestId('au-may-send')
    const toggle = box.getByRole('switch', { name: 'May send during automations' })
    await expect(toggle).toBeDisabled()
    await expect(box.getByTestId('au-may-send-blocked')).toContainText('research-assistant does not allow this')
    if (SHOTS) await box.screenshot({ path: `${SHOTS}/automation-may-send-blocked.png` })
    await box.getByTestId('au-may-send-allow').click()
    await expect(box.getByTestId('au-may-send-blocked')).toHaveCount(0)
    expect(s.calls.find(c => c.method === 'PUT' && c.url === '/api/chats/agents/a1').body.builtins).toEqual(['memory.write', 'act.send'])
    await expect(toggle).not.toBeChecked()
    await toggle.click()
    if (SHOTS) await box.screenshot({ path: `${SHOTS}/automation-may-send-on.png` })
    await page.getByTestId('au-editor-save').click()
    await expect(page.getByTestId('au-editor-save')).toBeDisabled()
    expect(s.calls.filter(c => c.method === 'PUT' && c.url === '/api/chats/triggers/t1').pop().body.acts).toEqual(['act.send'])
  })
})
