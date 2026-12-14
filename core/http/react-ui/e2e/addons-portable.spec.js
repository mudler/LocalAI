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

async function open(page) {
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
      inventory: { addons, handoffs },
      export: { archive: archive.toString('base64') },
      preview: {
        addons: addons.slice(0, 2), users: ['source-user'], agents: ['source-agent', 'optional-bot'], omissions: ['Optional bot omitted'],
        conflicts: ['mail'], blockers: body.users?.['source-user'] ? [] : ['Missing owner'],
        restore_id: 'restore-1',
      },
      restore: pending,
      handoff: { paused: [] },
    }
    return r.fulfill({ json: result[action] })
  })
  await page.goto('/app/addons?manage=slack')
  await page.getByText('Portable backups', { exact: true }).click()
  return calls
}

test('export selected add-ons in one encrypted file', async ({ page }) => {
  const calls = await open(page)
  await expect(page.getByRole('checkbox', { name: /github/ })).toBeDisabled()
  await page.getByRole('checkbox', { name: /mail/ }).check()
  const download = page.getByRole('button', { name: 'Download archive' })
  await expect(download).toBeDisabled()
  await page.getByLabel('Passphrase').fill(passphrase)
  const file = page.waitForEvent('download')
  await download.click()
  const path = await (await file).path()
  expect(await readFile(path)).toEqual(archive)
  expect(calls.at(-1)).toMatchObject({ action: 'export', ids: ['slack', 'mail'], passphrase })
})

test('require reviewed mappings, replacement consent and a separate handoff', async ({ page }) => {
  const calls = await open(page)
  await page.getByRole('button', { name: 'Import archive' }).click()
  await page.getByLabel('Archive file').setInputFiles({ name: 'backup.bin', mimeType: 'application/octet-stream', buffer: archive })
  await page.getByLabel('Passphrase').fill(passphrase)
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
  await page.reload()
  await page.getByText('Portable backups', { exact: true }).click()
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
  await page.getByRole('button', { name: 'Import archive' }).click()
  await page.getByLabel('Archive file').setInputFiles({ name: 'backup.bin', mimeType: 'application/octet-stream', buffer: archive })
  const password = page.getByLabel('Passphrase')
  const preview = page.getByRole('button', { name: 'Preview restore' })
  await password.fill(passphrase)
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
