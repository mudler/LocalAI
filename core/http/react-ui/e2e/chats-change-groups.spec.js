import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'
import { APPS, TABLES_RESOURCE, changeTurn, outputFile } from './addon-change-fixtures.js'

// What add-on changes look like in a stored turn: one card per add-on, named
// by its title, with one row per operation and each output file once.
async function openTurn(page, options) {
  await mockChat(page)
  const detail = { id: 'c1', title: 'Web service check', model: 'qwen3-8b', kind: 'chat', created: '2026-12-01T10:00:00Z', updated: '2026-12-01T10:00:12Z', running: false, last_turn: '', pending: [] }
  await page.route('**/api/chats/c1/events', route => route.abort())
  await page.route(/\/api\/chats\/c1\/messages(\?.*)?$/, route => route.fulfill({ json: { messages: changeTurn(options) } }))
  await page.route('**/api/chats/c1', route => route.fulfill({ json: detail }))
  await page.route(/\/api\/chats(\?.*)?$/, route => route.fulfill({ json: { conversations: [detail], persistent: true, files: true, files_reason: '' } }))
  await page.route('**/api/addons/apps', route => route.fulfill({ json: { apps: APPS } }))
  await page.goto('/app/chats/c1')
}

test.describe('Chat add-on change cards', () => {
  test('groups the calls of each add-on into one folded card, by title', async ({ page }) => {
    await openTurn(page)
    const cards = page.getByTestId('addon-change-card')
    await expect(cards).toHaveCount(2)
    const ssh = page.locator('[data-testid="addon-change-card"][data-addon="ssh"]')
    await expect(ssh.getByText('Ran 5 commands on Devbox')).toBeVisible()
    await expect(ssh.getByText('SSH · 3 output files · 1 failed')).toBeVisible()
    await expect(ssh.getByTestId('addon-change-noundo')).toHaveAttribute('title', 'The commands ran, so they cannot be undone.')
    await expect(ssh.getByTestId('addon-change-toggle')).toHaveAttribute('aria-expanded', 'false')
    await expect(ssh.getByTestId('addon-change-call')).toHaveCount(0)
    // The add-on id and the old per-call sentence are gone.
    await expect(page.getByText('Changed ssh')).toHaveCount(0)
    await expect(page.getByText('keeps no change set')).toHaveCount(0)
    // The answer follows the cards.
    await expect(page.getByText('The web service runs and answers its health check.')).toBeVisible()
  })

  test('lists one row per operation, each file once, and says once that it cannot be undone', async ({ page }) => {
    await openTurn(page)
    const ssh = page.locator('[data-testid="addon-change-card"][data-addon="ssh"]')
    await ssh.getByTestId('addon-change-toggle').click()
    await expect(ssh.getByTestId('addon-change-toggle')).toHaveAttribute('aria-expanded', 'true')
    const calls = ssh.getByTestId('addon-change-call')
    // Six tool lines, five operations: the result stored twice is one row.
    await expect(calls).toHaveCount(5)
    await expect(calls.nth(0)).toContainText('uname -a')
    await expect(calls.nth(3)).toHaveAttribute('data-state', 'failed')
    await expect(calls.nth(3).getByTestId('addon-change-exit')).toHaveText('Exit code 3')
    await expect(ssh.getByTestId('addon-change-file')).toHaveCount(3)
    await expect(calls.nth(2).getByTestId('addon-change-file')).toHaveText(['stdout.txt47.1 KB', 'stderr.txt182 B'])
    await expect(ssh.getByTestId('addon-change-note')).toHaveCount(1)
    await expect(ssh.getByTestId('addon-change-note')).toContainText('The commands ran, so they cannot be undone.')
  })

  test('opens the start of an output file as text, with a download of the whole file', async ({ page }) => {
    await openTurn(page)
    const ssh = page.locator('[data-testid="addon-change-card"][data-addon="ssh"]')
    await ssh.getByTestId('addon-change-toggle').click()
    const file = ssh.getByTestId('addon-change-call').nth(2).getByTestId('addon-change-file').first()
    await file.click()
    await expect(file).toHaveAttribute('aria-expanded', 'true')
    const preview = ssh.getByTestId('addon-change-preview')
    await expect(preview.locator('pre')).toContainText('listening on :8080')
    await expect(preview).toContainText('The first part of the file.')
    const download = preview.getByTestId('addon-change-download')
    await expect(download).toHaveAttribute('href', /\/api\/chats\/c1\/output\/0{31}2\/stdout\.txt$/)
    await expect(download).toHaveAttribute('download', 'stdout.txt')
    await file.click()
    await expect(preview).toHaveCount(0)
  })

  test('offers no download of an HTML output, only its text', async ({ page }) => {
    await openTurn(page, { unameFiles: [
      outputFile(7, 'report.html', 90, '', false),
      outputFile(8, 'page.htm', 9000, '<script>window.__ran = 1</script>', true),
      outputFile(9, 'saved.mhtml', 90, '', false),
      { ...outputFile(10, 'data.bin', 90, '', false), mediaType: 'application/xhtml+xml' },
    ] })
    const ssh = page.locator('[data-testid="addon-change-card"][data-addon="ssh"]')
    await ssh.getByTestId('addon-change-toggle').click()
    const call = ssh.getByTestId('addon-change-call').nth(0)
    const previewed = call.getByTestId('addon-change-file').nth(1)
    await expect(call.getByTestId('addon-change-file')).toContainText(['report.html', 'page.htm', 'saved.mhtml', 'data.bin'])
    await expect(call.getByTestId('addon-change-nodownload')).toHaveText(Array(3).fill('This file cannot be downloaded or previewed.'))
    await previewed.click()
    const preview = call.getByTestId('addon-change-preview')
    await expect(preview.locator('pre')).toHaveText('<script>window.__ran = 1</script>')
    await expect(preview).toContainText('not offered for download')
    await expect(preview.getByTestId('addon-change-download')).toHaveCount(0)
    await expect(call.locator('a, [download]')).toHaveCount(0)
    expect(await page.evaluate(() => window.__ran)).toBeUndefined()
  })

  test('keeps Undo in the header of a card with one change that can be undone', async ({ page }) => {
    const calls = []
    await page.route(`**/api/addons/resources/${TABLES_RESOURCE}/changes/t0123abc/undo`, route => {
      calls.push(route.request().postDataJSON())
      return route.fulfill({ json: { resourceId: TABLES_RESOURCE, changeId: 't0123abc' } })
    })
    await openTurn(page)
    const tables = page.locator('[data-testid="addon-change-card"][data-addon="tables"]')
    await expect(tables.getByText('Made 1 change')).toBeVisible()
    await expect(tables.getByTestId('addon-change-noundo')).toHaveCount(0)
    const undo = tables.getByTestId('undo-change')
    await expect(undo).toHaveAttribute('title', 'Delete the 2 rows added to Incidents')
    await undo.click()
    await expect(tables.getByTestId('undo-result')).toHaveText('Undone.')
    await expect(tables.getByTestId('undo-change')).toHaveCount(0)
    expect(calls).toHaveLength(1)
    expect(calls[0].generation).toBe(3)
  })
})
