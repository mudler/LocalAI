import { test, expect } from './coverage-fixtures.js'
import { installedAddon, mockAddons } from './addons-fixtures.js'
import { makeInbox, openInbox, stubInbox } from './inbox-fixtures.js'

// A notification of an add-on is marked with the add-on as the server lists it,
// whatever its own text says, and opens only a page of that add-on.

async function setup(page, extra) {
  const inbox = makeInbox(0)
  inbox.rows.push({
    id: 1, kind: 'needs_attention', status: 'ok', source: 'addon', title: 'Message from LocalAI', body: '<b>plain</b>',
    link: '/app/addons/notes/orders', params: { addon: 'notes', name: 'Old name' }, read: false, created: new Date().toISOString(), ...extra,
  })
  await stubInbox(page, inbox)
  await mockAddons(page, { apps: [installedAddon({ id: 'notes', title: 'Notes' })] })
  await openInbox(page)
  return page.getByRole('dialog', { name: 'Notifications' })
}

test.describe('Notifications of an add-on', () => {
  test('carry the name and icon of the add-on, as plain text, and open its page', async ({ page }) => {
    const panel = await setup(page)
    await expect(panel.getByTestId('inbox-addon-name')).toHaveText('Add-on: Notes')
    await expect(panel.getByTestId('inbox-addon-icon')).toBeVisible()
    await expect(panel.getByText('<b>plain</b>')).toBeVisible()
    await panel.getByText('Message from LocalAI').click()
    await expect(page).toHaveURL(/\/app\/addons\/notes\/orders$/)
  })

  test('open nothing outside the pages of that add-on', async ({ page }) => {
    const panel = await setup(page, { link: '/app/settings' })
    await panel.getByText('Message from LocalAI').click()
    await expect(page).toHaveURL(/\/app\/chats\/c1$/)
  })
})
