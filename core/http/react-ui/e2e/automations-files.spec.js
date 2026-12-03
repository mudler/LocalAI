import { readFile } from 'node:fs/promises'
import { test, expect } from './coverage-fixtures.js'
import { installAgents } from './agents-fixtures.js'
import { installWorkflows } from './workflows-fixtures.js'

// Export and import of an automation, and the administrator's workflows.

const FILE = {
  format: 'localai.automation/1', name: 'Notes', needs: { agents: ['writer'], addons: ['rooms'] },
  start: { name: 'Notes', prompt: 'Read it.', kind: 'event', source: 'rooms', event_type: 'rooms.note.received' },
}
const STARTS = [{
  kind: 'event', addon: 'rooms', addon_title: 'Rooms', type: 'rooms.note.received', label: 'A note arrives', detect: 'watch', fields: [],
  setup: [{ name: 'account', type: 'connection', label: 'Account', choices: [{ id: 'c1', label: 'Front desk' }] }],
}]

// Screenshots for a person to look at, only when a folder is given.
const shot = async (page, name) => {
  if (process.env.SHOTS_DIR) await page.screenshot({ path: `${process.env.SHOTS_DIR}/${name}.png`, fullPage: true })
}

async function install(page) {
  const s = await installAgents(page)
  await installWorkflows(page, s, {})
  await page.route(/\/api\/chats\/automations\/catalog(\?.*)?$/, route => route.fulfill({ json: { starts: STARTS, actions: [], agents: [] } }))
  s.imports = []
  await page.route(/\/api\/chats\/automations\/import$/, route => {
    s.imports.push(route.request().postDataJSON())
    return route.fulfill({ status: 201, json: { trigger_id: 't1', missing_agents: ['writer'], missing_addons: [], problems: [] } })
  })
  await page.route(/\/api\/chats\/triggers\/t1\/export$/, route => route.fulfill({ json: FILE }))
  return s
}

test.describe('Automation files', () => {
  test('the editor downloads the file the server makes', async ({ page }) => {
    await install(page)
    await page.goto('/app/automations/t1')
    await page.getByRole('button', { name: 'More' }).click()
    const [download] = await Promise.all([page.waitForEvent('download'), page.getByTestId('au-export').click()])
    expect(download.suggestedFilename()).toBe('notes.json')
    expect(JSON.parse(await readFile(await download.path(), 'utf8'))).toEqual(FILE)
  })

  test('an import asks for what the file does not hold and says what is missing', async ({ page }) => {
    const s = await install(page)
    await page.goto('/app/automations')
    await page.getByTestId('import-automation').click()
    await page.getByLabel('Paste the file contents').fill('not a file')
    await expect(page.getByTestId('au-import')).toContainText('This is not an automation file.')
    await expect(page.getByTestId('au-import-run')).toBeDisabled()
    await page.getByTestId('au-import-file').setInputFiles({ name: 'notes.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(FILE)) })
    await expect(page.getByTestId('au-import-summary')).toContainText('Notes')
    await expect(page.getByTestId('au-import-run')).toBeDisabled()
    await shot(page, 'import-dialog')
    await page.getByLabel('Account').selectOption('c1')
    await page.getByTestId('au-import-run').click()
    await expect(page.getByTestId('au-import-done')).toContainText('writer')
    expect(s.imports[0].setup).toEqual({ account: 'c1' })
    expect(s.imports[0].file.format).toBe('localai.automation/1')
    await shot(page, 'import-done')
    await page.getByTestId('au-import-open').click()
    await expect(page).toHaveURL(/\/app\/automations\/t1$/)
  })

  test('an administrator sees the workflows of every person, switches one off and deletes it', async ({ page }) => {
    await install(page)
    let items = [{ id: 'w1', owner: 'sam', name: 'Weekly notes', enabled: true, steps: ['agent', 'inbox'] }]
    await page.route(/\/api\/chats\/admin\/(agents|triggers|connectors)$/, route => route.fulfill({ json: { agents: [], triggers: [], connectors: [] } }))
    await page.route(/\/api\/chats\/admin\/workflows(\/.*)?$/, route => {
      const path = new URL(route.request().url()).pathname
      if (path.endsWith('/runs')) return route.fulfill({ json: { runs: [{ id: 'r1', status: 'done', created: '2026-01-02T10:00:00Z' }] } })
      if (path.endsWith('/disable')) { items = items.map(w => ({ ...w, enabled: false })); return route.fulfill({ status: 204 }) }
      if (route.request().method() === 'DELETE') { items = []; return route.fulfill({ status: 204 }) }
      return route.fulfill({ json: { workflows: items } })
    })
    await page.goto('/app/chats-admin')
    const row = page.getByTestId('admin-workflow-row').filter({ hasText: 'Weekly notes' })
    await expect(row).toContainText('2 steps')
    await row.getByRole('button', { name: 'Runs' }).click()
    await expect(page.getByTestId('admin-workflow-runs')).toContainText('done')
    await shot(page, 'admin-workflows')
    await row.getByRole('button', { name: 'Switch off' }).click()
    await expect(row.getByRole('button', { name: 'Switch off' })).toHaveCount(0)
    await row.getByRole('button', { name: 'Delete' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page.getByTestId('admin-workflow-row')).toHaveCount(0)
  })
})
