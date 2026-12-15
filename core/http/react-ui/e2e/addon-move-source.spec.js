import { test, expect } from './coverage-fixtures.js'
import { ADMIN, MEMBER, app, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// The move of an add-on installed from an unsigned file to a library. The
// add-on and the API are stubbed; the server's rules have their own specs.

const DIGEST = `sha256:${'b'.repeat(64)}`
const TARGET = { sourceId: 'team', sourceName: 'Team library', version: '1.3.0', selection: '1.3.0' }
const uploaded = (over = {}) => installedAddon({ sourceId: 'local-file', verification: 'sha256', selection: '', moveTargets: [TARGET], ...over })
const PREVIEW = {
  digest: DIGEST, version: '1.3.0', revision: 4, nonce: 'nonce-move', installed: true, official: false, signer: 'release@team.example',
  requested: { required: ['workspace.materialize'], optional: [] },
  ops: [{ name: 'workspace.materialize', title: 'Write files', status: 'not_allowed', required: true }],
  move: { previousReceipt: 'previous-1', fromOrigin: 'Local file', fromVersion: '1.2.0', fromDigest: 'sha256:aa', toSourceId: 'team', toSourceName: 'Team library' },
}

async function open(page, { user = ADMIN, record = uploaded(), preview, install } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(user, { addons: true }) }))
  const state = await mockAddons(page, { apps: [app({ mainPage: undefined, hasUI: false })], installed: [record] })
  const sent = { previews: [], installs: [] }
  await page.route('**/api/addons/host-grants/preview', route => {
    sent.previews.push(route.request().postDataJSON())
    return route.fulfill(preview ? preview() : { json: PREVIEW })
  })
  await page.route('**/api/addons/host-grants/install', route => {
    const body = route.request().postDataJSON()
    sent.installs.push({ body, confirm: route.request().headers()['x-localai-confirm'] })
    if (install) return route.fulfill(install(sent.installs.length))
    Object.assign(state.installed[0], { sourceId: 'team', verification: 'sha256+sigstore', version: '1.3.0', generation: 4, moveTargets: undefined })
    return route.fulfill({ json: { OperationID: body.operationId, AddonID: 'notes', Phase: 'completed', Generation: 4 } })
  })
  await page.goto('/app/addons/notes')
  await expect(page.getByTestId('addon-detail')).toBeVisible()
  return sent
}

test.describe('Moving an uploaded add-on to a library', () => {
  test('names both origins, needs the tick and sends the confirmation for both packages', async ({ page }) => {
    const sent = await open(page)
    const notice = page.getByTestId('pane-move')
    await expect(notice).toContainText('Team library')
    await notice.getByRole('button', { name: /Move Notes to Team library/ }).click()

    const dialog = page.getByTestId('move-dialog')
    await expect(dialog.getByTestId('move-from')).toContainText('Local file, unsigned, version 1.2.0')
    await expect(dialog.getByTestId('move-to')).toContainText('Team library, version 1.3.0')
    await expect(dialog.getByTestId('move-signer')).toHaveText('release@team.example')
    await expect(dialog.getByTestId('move-warning')).toContainText('gets all the data Notes holds')
    await expect(dialog).toContainText('Write files')
    expect(sent.previews).toEqual([{ sourceId: 'team', addonId: 'notes', version: '1.3.0', move: true }])

    const confirm = dialog.getByTestId('move-confirm')
    await expect(confirm).toBeDisabled()
    expect(sent.installs).toEqual([])
    await dialog.getByTestId('move-ack').check()
    await confirm.click()

    await expect(dialog).toHaveCount(0)
    await expect(page.getByTestId('pane-move')).toHaveCount(0)
    expect(sent.installs).toHaveLength(1)
    const { body, confirm: header } = sent.installs[0]
    expect(header).toBe(`notes@${DIGEST}@previous-1`)
    expect(body).toMatchObject({
      action: 'upgrade', sourceId: 'team', addonId: 'notes', version: '1.3.0',
      move: { previousReceipt: 'previous-1', confirm: true },
      approve: { digest: DIGEST, nonce: 'nonce-move', revision: 4, ops: ['workspace.materialize'] },
    })
  })

  test('a refusal changes nothing, says why and asks for a new review', async ({ page }) => {
    const sent = await open(page, {
      install: () => ({ status: 409, json: { error: { type: 'move_other_publisher', message: 'refused', code: 409 } } }),
    })
    await page.getByTestId('pane-move').getByRole('button').click()
    const dialog = page.getByTestId('move-dialog')
    await dialog.getByTestId('move-ack').check()
    await dialog.getByTestId('move-confirm').click()
    await expect(dialog.getByTestId('move-failed')).toContainText('Another publisher signed an earlier version')
    await expect(dialog.getByTestId('move-confirm')).toBeDisabled()
    await dialog.getByRole('button', { name: 'Review again' }).click()
    await expect(dialog.getByTestId('move-failed')).toHaveCount(0)
    await expect.poll(() => sent.previews.length).toBe(2)
  })

  test('a package that does not start is not reported as a missing permission', async ({ page }) => {
    // What the server answers when the new package does not start.
    await open(page, {
      install: () => ({ status: 403, json: { error: { type: 'addon_error', message: 'Addon request denied', code: 403 } } }),
    })
    await page.getByTestId('pane-move').getByRole('button').click()
    const dialog = page.getByTestId('move-dialog')
    await dialog.getByTestId('move-ack').check()
    await dialog.getByTestId('move-confirm').click()
    await expect(dialog.getByTestId('move-failed')).toContainText('The version you had stays installed')
    await expect(dialog.getByTestId('move-failed')).not.toContainText('denied')
  })

  test('a library that cannot take the data is explained before anything can be confirmed', async ({ page }) => {
    await open(page, { preview: () => ({ status: 409, json: { error: { type: 'move_version_older', message: 'refused', code: 409 } } }) })
    await page.getByTestId('pane-move').getByRole('button').click()
    const dialog = page.getByTestId('move-dialog')
    await expect(dialog.getByTestId('move-preview-error')).toContainText('older version')
    await expect(dialog.getByTestId('move-confirm')).toBeDisabled()
    await expect(dialog.getByTestId('move-ack')).toHaveCount(0)
  })

  test('nothing is offered without a library that has the add-on, or to someone who is not an administrator', async ({ page }) => {
    await open(page, { record: uploaded({ moveTargets: undefined }) })
    await expect(page.getByTestId('addon-detail-tab-updates')).toBeVisible()
    await expect(page.getByTestId('pane-move')).toHaveCount(0)
    await page.unrouteAll({ behavior: 'ignoreErrors' })
    await open(page, { user: MEMBER })
    await expect(page.getByTestId('pane-move')).toHaveCount(0)
  })
})
