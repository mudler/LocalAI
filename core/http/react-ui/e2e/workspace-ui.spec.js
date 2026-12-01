import { test, expect } from './coverage-fixtures.js'
import { mockChat } from './chat-fixtures.js'

// The files page with the API stubbed, for the states a real server does not
// produce on demand: files off, an empty folder, a failed call.

test.describe('Files page with a stubbed API', () => {
  test.beforeEach(async ({ page }) => {
    await mockChat(page)
    await page.route(/\/api\/chats\/agents(\?.*)?$/, route => route.fulfill({ json: { agents: [] } }))
    // These API-state tests must not refresh from other tests' real file writes.
    // Keep the workspace stream idle without reconnects triggering a resync.
    await page.addInitScript(() => {
      const NativeEventSource = window.EventSource
      window.EventSource = class extends EventTarget {
        constructor(url, options) {
          super()
          if (new URL(url, location.href).pathname !== '/api/workspace/events') return new NativeEventSource(url, options)
        }
        close() {}
      }
    })
  })

  test('says why files are off, and offers nothing to do', async ({ page }) => {
    await page.route(/\/api\/chats\/files(\/trash)?(\?.*)?$/, route => route.fulfill({
      status: 409, json: { error: { type: 'files_off', message: 'There is no data path, so files are off.', code: 409 } },
    }))
    await page.goto('/app/files')
    await expect(page.getByTestId('files-off')).toContainText('There is no data path')
    await expect(page.getByRole('button', { name: 'Upload' })).toHaveCount(0)
  })

  test('an upload that fails says why in the tray, and Try again sends it again', async ({ page }) => {
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: [] } }))
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => route.fulfill({ json: { path: '/', entries: [] } }))
    let puts = 0
    await page.route('**/api/chats/files/content*', route => {
      puts++
      if (puts === 1) return route.fulfill({ status: 500, json: { error: { message: 'disk full', code: 500 } } })
      return route.fulfill({ json: { path: '/a.txt', name: 'a.txt', kind: 'file', size: 1, version: 1, rev: 2 } })
    })
    await page.goto('/app/files')
    await page.getByTestId('ws-file-input').setInputFiles({ name: 'a.txt', mimeType: 'text/plain', buffer: Buffer.from('x') })
    const row = page.getByTestId('ws-upload-row').filter({ hasText: 'a.txt' })
    await expect(row).toContainText('The server could not save it. The server said: disk full.')
    await expect(page.getByTestId('ws-upload-tray')).toContainText('1 upload failed')
    await expect(page.getByTestId('ws-upload-live')).toContainText('Could not upload a.txt.')
    await row.getByRole('button', { name: 'Try a.txt again' }).click()
    await expect(row).toContainText('Uploaded')
    expect(puts).toBe(2)
  })

  test('a failed action shows its error until it is dismissed', async ({ page }) => {
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: [] } }))
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => {
      if (route.request().method() === 'GET') return route.fulfill({ json: { path: '/', entries: [{ path: '/a.txt', name: 'a.txt', kind: 'file', size: 1, version: 1 }] } })
      return route.fulfill({ status: 500, json: { error: { message: 'boom', code: 500 } } })
    })
    await page.goto('/app/files')
    await page.getByTestId('ws-row').filter({ hasText: 'a.txt' }).getByRole('button', { name: 'More actions for a.txt' }).click()
    await page.getByRole('menuitem', { name: 'Move to Trash' }).click()
    await expect(page.getByRole('alert')).toContainText('boom')
    await page.getByRole('button', { name: 'Dismiss' }).click()
    await expect(page.getByRole('alert')).toHaveCount(0)
  })

  test('a slow delete leaves the list at once and the page stays usable', async ({ page }) => {
    const files = [
      { path: '/big', name: 'big', kind: 'dir', version: 1 },
      { path: '/a.txt', name: 'a.txt', kind: 'file', size: 1, version: 1 },
    ]
    let deleted = false
    let release
    const gate = new Promise(resolve => { release = resolve })
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: deleted ? [{ rev: 5, paths: ['/big'] }] : [] } }))
    await page.route(/\/api\/chats\/files(\?.*)?$/, async route => {
      if (route.request().method() === 'DELETE') {
        await gate // the server is still deleting the folder
        deleted = true
        return route.fulfill({ json: { deleted: true } })
      }
      return route.fulfill({ json: { path: '/', entries: deleted ? files.slice(1) : files } })
    })
    await page.goto('/app/files')
    const big = page.getByTestId('ws-row').filter({ hasText: 'big' })
    await expect(big).toBeVisible()
    await big.getByRole('button', { name: 'More actions for big' }).click()
    await page.getByRole('menuitem', { name: 'Move to Trash' }).click()

    // The folder is gone from the list while the request still runs, and the
    // rest of the page answers: the Trash tab opens.
    await expect(big).toHaveCount(0)
    await expect(page.getByTestId('ws-row').filter({ hasText: 'a.txt' })).toBeVisible()
    await page.getByRole('tab', { name: /Trash/ }).click()
    await page.getByRole('tab', { name: /Files/ }).click()
    await expect(big).toHaveCount(0)

    release()
    await expect(page.getByTestId('ws-toast')).toBeVisible()
    await expect(big).toHaveCount(0)
  })

  test('a delete that fails brings the entry back and says why', async ({ page }) => {
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: [] } }))
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => {
      if (route.request().method() === 'DELETE') return route.fulfill({ status: 500, json: { error: { message: 'boom', code: 500 } } })
      return route.fulfill({ json: { path: '/', entries: [{ path: '/a.txt', name: 'a.txt', kind: 'file', size: 1, version: 1 }] } })
    })
    await page.goto('/app/files')
    const row = page.getByTestId('ws-row').filter({ hasText: 'a.txt' })
    await row.getByRole('button', { name: 'More actions for a.txt' }).click()
    await page.getByRole('menuitem', { name: 'Move to Trash' }).click()
    await expect(page.getByRole('alert')).toContainText('boom')
    await expect(row).toBeVisible()
  })

  // A stub of the files API whose slow calls wait for release(). state holds
  // what the server "has": folder entries and Trash entries.
  async function stubFiles(page, { entries, trash, slow = [], fail = [] }) {
    let release
    const gate = new Promise(resolve => { release = resolve })
    const state = { entries: [...entries], trash: [...trash] }
    const totals = () => ({ files: state.trash.length, folders: 0, bytes: 0 })
    const boom = route => route.fulfill({ status: 500, json: { error: { message: 'boom', code: 500 } } })
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, async route => {
      if (route.request().method() === 'DELETE') {
        if (slow.includes('empty')) await gate
        if (fail.includes('empty')) return boom(route)
        const out = { files: state.trash.length, folders: 0, bytes: 0 }
        state.trash = []
        return route.fulfill({ json: out })
      }
      return route.fulfill({ json: { entries: state.trash, totals: totals() } })
    })
    await page.route(/\/api\/chats\/files\/trash\/\d+(\?.*)?$/, async route => {
      if (slow.includes('purge')) await gate
      if (fail.includes('purge')) return boom(route)
      state.trash = state.trash.filter(e => `/api/chats/files/trash/${e.rev}` !== new URL(route.request().url()).pathname)
      return route.fulfill({ json: { files: 1, folders: 0, bytes: 0 } })
    })
    await page.route('**/api/chats/files/undo', async route => {
      if (slow.includes('undo')) await gate
      if (fail.includes('undo')) return boom(route)
      const rev = route.request().postDataJSON().rev
      const gone = state.trash.find(e => e.rev === rev)
      state.trash = state.trash.filter(e => e.rev !== rev)
      state.entries.push({ path: gone.paths[0], name: gone.paths[0].slice(1), kind: 'file', size: 1, version: 1 })
      return route.fulfill({ json: { rev: rev + 1 } })
    })
    await page.route('**/api/chats/files/extract', async route => {
      if (slow.includes('extract')) await gate
      if (fail.includes('extract')) return boom(route)
      state.entries.push({ path: '/pack', name: 'pack', kind: 'dir', version: 1 })
      return route.fulfill({ json: { dest: '/pack', files: 2, rev: 9 } })
    })
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => route.fulfill({ json: { path: '/', entries: state.entries } }))
    return { release, state }
  }
  const trashed = (rev, name) => ({ rev, paths: [`/${name}`], title: name, at: Date.now(), files: 1, folders: 0, bytes: 1 })
  const zip = { path: '/pack.zip', name: 'pack.zip', kind: 'file', size: 9, version: 1 }

  async function extractZip(page) {
    await page.goto('/app/files')
    const row = page.getByTestId('ws-row').filter({ hasText: 'pack.zip' })
    await row.getByRole('button', { name: 'More actions for pack.zip' }).click()
    await page.getByRole('menuitem', { name: 'Extract here' }).click()
    return row
  }

  test('a slow extract marks the archive and leaves the page usable', async ({ page }) => {
    const { release } = await stubFiles(page, { entries: [zip], trash: [], slow: ['extract'] })
    const row = await extractZip(page)
    await expect(row.getByTestId('ws-extracting')).toBeVisible()
    // The page answers meanwhile: the Trash tab opens and closes.
    await page.getByRole('tab', { name: /Trash/ }).click()
    await page.getByRole('tab', { name: /Files/ }).click()
    await expect(row.getByTestId('ws-extracting')).toBeVisible()
    release()
    await expect(row.getByTestId('ws-extracting')).toHaveCount(0)
    await expect(page.getByTestId('ws-row')).toHaveCount(2)
  })

  test('a failed extract clears the marker and shows the error', async ({ page }) => {
    await stubFiles(page, { entries: [zip], trash: [], fail: ['extract'] })
    const row = await extractZip(page)
    await expect(page.getByRole('alert')).toContainText('boom')
    await expect(row.getByTestId('ws-extracting')).toHaveCount(0)
  })

  test('a slow restore keeps the entry in the Trash with a marker, and out of the file list', async ({ page }) => {
    const { release } = await stubFiles(page, { entries: [], trash: [trashed(5, 'a.txt')], slow: ['undo'] })
    await page.goto('/app/files')
    await page.getByRole('tab', { name: /Trash/ }).click()
    const row = page.getByTestId('ws-trash-row').filter({ hasText: 'a.txt' })
    await row.getByRole('button', { name: 'Restore' }).click()
    await expect(row.getByTestId('ws-trash-working')).toBeVisible()
    await expect(row.getByRole('button', { name: 'Restore' })).toBeDisabled()
    await page.getByRole('tab', { name: /Files/ }).click()
    await expect(page.getByTestId('ws-row')).toHaveCount(0)
    release()
    await expect(page.getByTestId('ws-row').filter({ hasText: 'a.txt' })).toBeVisible()
  })

  test('a failed restore clears the marker and shows the error', async ({ page }) => {
    await stubFiles(page, { entries: [], trash: [trashed(5, 'a.txt')], fail: ['undo'] })
    await page.goto('/app/files')
    await page.getByRole('tab', { name: /Trash/ }).click()
    const row = page.getByTestId('ws-trash-row').filter({ hasText: 'a.txt' })
    await row.getByRole('button', { name: 'Restore' }).click()
    await expect(page.getByRole('alert')).toContainText('boom')
    await expect(row.getByTestId('ws-trash-working')).toHaveCount(0)
    await expect(row.getByRole('button', { name: 'Restore' })).toBeEnabled()
  })

  test('a slow permanent delete hides the row at once', async ({ page }) => {
    const { release, state } = await stubFiles(page, { entries: [], trash: [trashed(5, 'a.txt'), trashed(6, 'b.txt')], slow: ['purge'] })
    await page.goto('/app/files')
    await page.getByRole('tab', { name: /Trash/ }).click()
    await page.getByTestId('ws-trash-row').filter({ hasText: 'a.txt' }).getByTestId('ws-purge').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete permanently' }).click()
    await expect(page.getByTestId('ws-trash-row')).toHaveCount(1)
    await expect(page.getByTestId('ws-trash-row').filter({ hasText: 'b.txt' })).toBeVisible()
    await page.getByRole('tab', { name: /Files/ }).click()
    await page.getByRole('tab', { name: /Trash/ }).click()
    release()
    await expect(page.getByTestId('ws-trash-done')).toBeVisible()
    expect(state.trash.map(e => e.rev)).toEqual([6])
  })

  test('a failed permanent delete restores the row and shows the error', async ({ page }) => {
    await stubFiles(page, { entries: [], trash: [trashed(5, 'a.txt')], fail: ['purge'] })
    await page.goto('/app/files')
    await page.getByRole('tab', { name: /Trash/ }).click()
    await page.getByTestId('ws-purge').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete permanently' }).click()
    await expect(page.getByRole('alert')).toContainText('boom')
    await expect(page.getByTestId('ws-trash-row')).toHaveCount(1)
  })

  test('Empty Trash hides every row at once and restores them when it fails', async ({ page }) => {
    const { release } = await stubFiles(page, { entries: [], trash: [trashed(5, 'a.txt'), trashed(6, 'b.txt')], slow: ['empty'], fail: ['empty'] })
    await page.goto('/app/files')
    await page.getByRole('tab', { name: /Trash/ }).click()
    await page.getByTestId('ws-empty-trash').click()
    await page.getByRole('alertdialog').getByRole('button', { name: /Delete permanently|Empty/ }).click()
    await expect(page.getByTestId('ws-trash-row')).toHaveCount(0)
    await page.getByRole('tab', { name: /Files/ }).click()
    await page.getByRole('tab', { name: /Trash/ }).click()
    release()
    await expect(page.getByRole('alert')).toContainText('boom')
    await expect(page.getByTestId('ws-trash-row')).toHaveCount(2)
  })

  test('a folder that cannot be read says so and offers Try again', async ({ page }) => {
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: [] } }))
    let lists = 0
    let readable = false
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => {
      lists++
      // Background reads must not recover this folder before the user retries.
      if (!readable) return route.fulfill({ status: 500, json: { error: { message: 'database locked', code: 500 } } })
      return route.fulfill({ json: { path: '/', entries: [{ path: '/a.txt', name: 'a.txt', kind: 'file', size: 1, version: 1 }] } })
    })
    await page.goto('/app/files')
    const error = page.getByTestId('ws-load-error')
    await expect(error).toContainText('Could not open Home.')
    await expect(error).toContainText('database locked')
    const beforeRetry = lists
    readable = true
    await error.getByRole('button', { name: 'Try again' }).click()
    await expect(page.getByTestId('ws-row').filter({ hasText: 'a.txt' })).toBeVisible()
    await expect(error).toHaveCount(0)
    expect(lists).toBeGreaterThan(beforeRetry)
  })

  test('shows the host preview of a file no add-on previews, and no add-on frame', async ({ page }) => {
    await page.route(/\/api\/chats\/files\/trash(\?.*)?$/, route => route.fulfill({ json: { entries: [] } }))
    await page.route(/\/api\/chats\/files(\?.*)?$/, route => route.fulfill({ json: { path: '/', entries: [
      { path: '/plan.docx', name: 'plan.docx', kind: 'file', size: 2048, version: 1 },
    ] } }))
    await page.goto('/app/files')
    await page.getByTestId('ws-row').filter({ hasText: 'plan.docx' }).getByRole('button', { name: 'plan.docx', exact: true }).click()
    const preview = page.getByTestId('file-preview')
    await expect(preview).toContainText('plan.docx')
    await expect(preview.getByTestId('ws-preview-meta')).toContainText('Document · 2.0 KB')
    await expect(page.getByTestId('addon-preview')).toHaveCount(0)
    await expect(preview.getByRole('link', { name: 'Download' })).toBeVisible()
    await preview.getByRole('button', { name: 'Close' }).click()
    await expect(preview).toHaveCount(0)
  })
})
