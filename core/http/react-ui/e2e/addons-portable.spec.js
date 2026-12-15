// SPDX-License-Identifier: MIT
import { readFile } from 'node:fs/promises'
import { test, expect } from './coverage-fixtures.js'
import { addonsScene, APPS } from './addons-refresh-fixtures.js'

const addons = [
  { id: 'slack', version: '1.0', format: '1', dependencies: ['mail'], omissions: ['cache'] },
  { id: 'mail', version: '1.0', format: '1' },
  { id: 'github', unsupported: 'External storage' },
]
const passphrase = 'test archive only'
const archive = Buffer.from([255, 0, 1])

async function open(page, { mode = 'one', previewAddons = addons.slice(0, 2), conflicts = ['mail'] } = {}) {
  const calls = []
  let handoffs = []
  await addonsScene(page, { apps: APPS.filter(a => addons.some(b => a.id === b.id)) })
  await page.route('**/api/auth/admin/users', r => r.fulfill({ json: { users: [{ id: 'user-2', name: 'Owner' }] } }))
  await page.route('**/api/addons/slack/recovery', r => r.fulfill({ json: { state: 'ready' } }))
  await page.route('**/api/addons/recovery/portable/*', r => {
    const action = r.request().url().split('/').pop()
    const body = r.request().postDataJSON()
    expect(body.operationId).toBeTruthy()
    expect(r.request().headers()['x-localai-confirm']).toBe(body.operationId)
    calls.push({ action, ...body })
    const pending = { restore_id: 'restore-1', paused: ['slack'] }
    if (action === 'restore') handoffs = [pending]
    if (action === 'handoff') handoffs = []
    const result = {
      inventory: { addons: addons.filter(a => !body.ids || body.ids.includes(a.id)), handoffs },
      export: { archive: archive.toString('base64') },
      preview: {
        addons: previewAddons, users: ['source-user'], agents: ['source-agent', 'optional-bot'], omissions: ['Optional bot omitted'],
        conflicts, blockers: body.users?.['source-user'] ? [] : ['Missing owner'],
        restore_id: 'restore-1',
      },
      restore: pending,
      handoff: { paused: [] },
    }
    return r.fulfill({ json: result[action] })
  })
  if (mode === 'one') {
    await page.goto('/app/addons?manage=slack')
    await page.getByText('Portable backups', { exact: true }).click()
  } else {
    await page.goto('/app/addons')
    await page.getByTestId('addons-portable').click()
    await expect(page.getByTestId('portable-sheet')).toBeVisible()
  }
  return calls
}

async function chooseImport(page) {
  await page.getByRole('tab', { name: 'Import archive' }).click()
  await page.getByLabel('Archive file').setInputFiles({ name: 'backup.bin', mimeType: 'application/octet-stream', buffer: archive })
  await page.getByLabel('Passphrase').fill(passphrase)
}

test('one add-on: export only that add-on, with no list of the others', async ({ page }) => {
  const calls = await open(page)
  const panel = page.locator('.ao-portable')
  await expect(panel.getByRole('checkbox')).toHaveCount(0)
  await expect(panel.getByText('GitHub')).toHaveCount(0)
  await expect(panel.getByText('Slack', { exact: true })).toBeVisible()
  await expect(panel.getByText('mail', { exact: true })).toBeVisible()
  await expect(panel.getByText('cache', { exact: true })).toBeVisible()
  const download = page.getByRole('button', { name: 'Download archive' })
  await expect(download).toBeDisabled()
  const pass = page.getByLabel('Passphrase')
  await pass.fill('short')
  await expect(panel.getByText('5 of 12 characters')).toBeVisible()
  await expect(download).toBeDisabled()
  await pass.fill(passphrase)
  await expect(panel.getByText('Good', { exact: true })).toBeVisible()
  await expect(pass).toHaveAttribute('type', 'password')
  await page.getByRole('button', { name: 'Show' }).click()
  await expect(pass).toHaveAttribute('type', 'text')
  const file = page.waitForEvent('download')
  await download.click()
  const path = await (await file).path()
  expect(await readFile(path)).toEqual(archive)
  expect(calls.filter(c => c.action === 'inventory').every(c => c.ids.join() === 'slack')).toBe(true)
  expect(calls.at(-1)).toMatchObject({ action: 'export', ids: ['slack'], passphrase })
  await expect(page.getByTestId('portable-result')).toContainText('Archive downloaded.')
})

test('many add-ons: select all, per add-on choice and a missing dependency', async ({ page }) => {
  const calls = await open(page, { mode: 'many' })
  const sheet = page.getByTestId('portable-sheet')
  await expect(sheet.getByRole('checkbox', { name: /github/i })).toBeDisabled()
  await expect(sheet.getByText('External storage')).toBeVisible()
  const all = sheet.getByRole('checkbox', { name: 'Select all' })
  await expect(sheet.getByText('0 of 2 selected')).toBeVisible()
  await sheet.getByRole('checkbox', { name: /slack/i }).check()
  await expect(sheet.getByText(/Requires mail, which is not selected/)).toBeVisible()
  await all.check()
  await expect(sheet.getByText('2 of 2 selected')).toBeVisible()
  await expect(sheet.getByText(/which is not selected/)).toHaveCount(0)
  await all.uncheck()
  await expect(sheet.getByText('0 of 2 selected')).toBeVisible()
  await sheet.getByRole('checkbox', { name: /mail/i }).check()
  await sheet.getByRole('checkbox', { name: /slack/i }).check()
  await sheet.getByLabel('Passphrase').fill(passphrase)
  const file = page.waitForEvent('download')
  await sheet.getByRole('button', { name: 'Download archive' }).click()
  expect(await readFile(await (await file).path())).toEqual(archive)
  expect(calls.at(-1)).toMatchObject({ action: 'export', ids: ['mail', 'slack'], passphrase })
})

test('one add-on: refuse an archive that holds other add-ons, accept one that holds only this one', async ({ page }) => {
  const calls = await open(page)
  await chooseImport(page)
  await page.getByRole('button', { name: 'Preview restore' }).click()
  await expect(page.locator('.ao-portable').getByRole('alert').filter({ hasText: 'also holds mail' })).toBeVisible()
  await page.getByLabel(/source-user/).fill('user-2')
  await page.getByLabel(/source-agent/).fill('agent-2')
  await page.getByRole('button', { name: 'Preview restore' }).click()
  await page.getByLabel('Replace existing data').check()
  await expect(page.getByRole('button', { name: 'Restore archive' })).toBeDisabled()
  expect(calls.some(c => c.action === 'restore')).toBe(false)
})

test('one add-on: restore an archive that holds only this add-on', async ({ page }) => {
  const calls = await open(page, { previewAddons: addons.slice(0, 1), conflicts: [] })
  await chooseImport(page)
  await page.getByRole('button', { name: 'Preview restore' }).click()
  await page.getByLabel(/source-user/).fill('user-2')
  await page.getByLabel(/source-agent/).fill('agent-2')
  await page.getByRole('button', { name: 'Preview restore' }).click()
  const restore = page.getByRole('button', { name: 'Restore archive' })
  await expect(restore).toBeEnabled()
  await expect(page.getByText('Existing data will be replaced')).toHaveCount(0)
  await restore.click()
  await expect(page.getByLabel('I stopped the source listeners')).toBeVisible()
  expect(calls.at(-1)).toMatchObject({ action: 'restore', replace: false })
})

test('require reviewed mappings, replacement consent and a separate handoff', async ({ page }) => {
  const calls = await open(page, { mode: 'many' })
  const sheet = page.getByTestId('portable-sheet')
  await chooseImport(page)
  const preview = page.getByRole('button', { name: 'Preview restore' })
  const restore = page.getByRole('button', { name: 'Restore archive' })
  await preview.click()
  await expect(page.getByText('Missing owner')).toBeVisible()
  await expect(restore).toBeDisabled()
  await expect(page.locator('.ao-portable option[value="user-2"]')).toHaveText('Owner')
  await expect(page.locator('.ao-portable option[value="a1"]')).toHaveText('Support')
  await page.getByLabel(/source-user/).fill('user-2')
  await page.getByLabel(/source-agent/).fill('agent-2')
  await expect(page.getByRole('link', { name: 'Import agent' })).toHaveAttribute('href', /\/agents$/)
  await preview.click()
  await expect(restore).toBeDisabled()
  await page.getByLabel('Replace existing data').check()
  await expect(page.getByText('Excluded Optional bot omitted')).toBeVisible()
  await expect(restore).toBeEnabled()
  await page.getByLabel(/source-agent/).fill('agent-3')
  await expect(restore).toBeDisabled()
  await preview.click()
  await expect(page.getByLabel('Replace existing data')).not.toBeChecked()
  await page.getByLabel('Replace existing data').check()
  await restore.click()
  await expect(page.getByLabel('I stopped the source listeners')).toBeVisible()
  expect(calls.at(-1)).toMatchObject({
    action: 'restore', archive: archive.toString('base64'), replace: true, restore_id: 'restore-1',
    users: { 'source-user': 'user-2' }, agents: { 'source-agent': 'agent-3' },
  })
  await sheet.getByRole('button', { name: 'Close' }).click()
  await page.reload()
  await page.getByTestId('addons-portable').click()
  const resume = page.getByRole('button', { name: 'Resume connectors' })
  await expect(resume).toBeDisabled()
  await page.getByLabel('I stopped the source listeners').check()
  const reason = 'Reauthorize the connector on the source and export a new backup before handoff.'
  await page.route('**/api/addons/recovery/portable/handoff', r => r.fulfill({
    json: { restore_id: 'restore-1', paused: ['slack'], blockers: [reason] },
  }), { times: 1 })
  await resume.click()
  await expect(page.locator('.ao-portable').getByRole('alert')).toHaveText(reason)
  await expect(page.getByText('Paused connectors slack')).toBeVisible()
  await resume.click()
  await expect(resume).toHaveCount(0)
  await expect(page.getByText(reason)).toHaveCount(0)
  expect(calls.at(-1)).toMatchObject({ action: 'handoff', restore_id: 'restore-1', source_stopped: true })
})

test('discard consent when the passphrase changes and hide server error details', async ({ page }) => {
  const calls = await open(page)
  await chooseImport(page)
  const password = page.getByLabel('Passphrase')
  const preview = page.getByRole('button', { name: 'Preview restore' })
  await preview.click()
  await page.getByLabel('Replace existing data').check()
  await password.fill('different password')
  await expect(page.getByLabel('Replace existing data')).toHaveCount(0)
  await page.route('**/api/addons/recovery/portable/preview', r => r.fulfill({
    status: 400, json: { error: { type: 'backup_corrupt', message: 'untrusted error details' } },
  }))
  await preview.click()
  await expect(page.locator('.ao-portable').getByRole('alert')).toHaveText('The backup failed verification and was not used.')
  await expect(page.getByRole('button', { name: 'Restore archive' })).toHaveCount(0)
  expect(calls.some(c => c.action === 'restore')).toBe(false)
})
