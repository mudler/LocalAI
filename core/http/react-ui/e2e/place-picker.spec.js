import { test, expect } from './coverage-fixtures.js'
import { ADDON, mockPlaces, grant, LAST_OK } from './places-fixtures.js'

// The place picker: where an add-on may reach the person. The API is stubbed.

const picker = (page) => page.getByTestId('place-picker')
const row = (page, id) => picker(page).locator(`[data-place="${id}"]`)
const places = (state) => state.writes.filter((w) => w.path.includes('/places'))

async function open(page, options) {
  const state = await mockPlaces(page, options)
  await page.goto(`/app/addons/${ADDON}?tab=setup`)
  await page.getByTestId('choose-places').click()
  await expect(picker(page)).toBeVisible()
  await expect(row(page, 'ops')).toBeVisible()
  return state
}

test.describe('Place picker', () => {
  test('lists places in groups, says what each is, and saves what is confirmed', async ({ page }) => {
    const state = await open(page)
    await expect(picker(page).getByTestId('place-group-suggested')).toContainText('#ops · Team Bot')
    await expect(picker(page).getByTestId('place-group-other')).toContainText('Your chat · Team Bot')
    await expect(row(page, 'dm')).toContainText('Direct chat')
    await expect(row(page, 'lobby')).toContainText('Only strangers wrote here')
    await expect(row(page, 'ops')).toContainText('Unverified people can read')
    await expect(picker(page).getByTestId('place-confirm')).toBeDisabled()
    expect(places(state)).toEqual([])

    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await picker(page).getByRole('checkbox', { name: 'LocalAI notifications' }).check()
    const consent = picker(page).getByTestId('place-consent')
    await expect(consent).toContainText('Weekly Digest will be able to post in #ops · Team Bot.')
    await expect(consent).toContainText('People you have not verified can read #ops.')
    await expect(row(page, 'ops').getByTestId('place-answer-me')).toBeChecked()
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page)).toBeHidden()
    expect(places(state).map((w) => [w.method, w.body, w.confirm])).toEqual([
      ['PUT', { place: 'ops', answer: 'me' }, ADDON],
      ['PUT', { place: 'inbox', answer: 'me' }, ADDON],
    ])
    await expect(page.getByTestId('granted-place')).toHaveCount(2)
    await expect(page.getByTestId('setup-rail')).toContainText('#ops · Team Bot')
  })

  test('a place the add-on has stays checked and is not saved again', async ({ page }) => {
    const state = await open(page, { grants: [grant('ops')], delegation: 'dlg_x' })
    await expect(row(page, 'ops').getByRole('checkbox')).toBeChecked()
    await expect(row(page, 'ops').getByRole('checkbox')).toBeDisabled()
    await expect(picker(page).getByTestId('place-confirm')).toBeDisabled()
    await picker(page).getByRole('checkbox', { name: '#general · Team Bot' }).check()
    await expect(picker(page).getByTestId('place-consent')).not.toContainText('#ops')
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page)).toBeHidden()
    expect(places(state).map((w) => w.body.place)).toEqual(['general'])
  })

  test('cancel changes nothing, and Escape is a cancel', async ({ page }) => {
    const state = await open(page)
    await picker(page).getByRole('checkbox', { name: '#general · Team Bot' }).check()
    await picker(page).getByTestId('place-cancel').click()
    await expect(picker(page)).toBeHidden()
    await page.getByTestId('choose-places').click()
    await expect(row(page, 'general').getByRole('checkbox')).not.toBeChecked()
    await page.keyboard.press('Escape')
    await expect(picker(page)).toBeHidden()
    expect(places(state)).toEqual([])
    await expect(page.getByTestId('granted-empty')).toBeVisible()
  })

  test('a test says that it was sent, and shows the real error when it was not', async ({ page }) => {
    let n = 0
    const state = await open(page, { test: () => (n++ === 0 ? { ok: true, queued: false } : { ok: false, queued: false, reason: 'not_in_channel', error: 'The bot is not in the channel' }) })
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await row(page, 'ops').getByTestId('place-test').click()
    await expect(row(page, 'ops').getByTestId('place-test-result')).toContainText('Test sent.')
    await row(page, 'ops').getByTestId('place-test').click()
    await expect(row(page, 'ops').getByTestId('place-test-result')).toContainText('not_in_channel: The bot is not in the channel')
    expect(places(state).map((w) => w.body)).toEqual([{ place: 'ops' }, { place: 'ops' }])
  })

  test('an unavailable place says why and is fixed with one action', async ({ page }) => {
    const state = await open(page)
    const dev = row(page, 'dev')
    await expect(dev).toContainText('The connection Lab Bot is off.')
    await expect(dev.getByRole('checkbox')).toHaveCount(0)
    await dev.getByTestId('place-turn-on').click()
    await expect(picker(page).getByTestId('place-group-unavailable')).toHaveCount(0)
    await expect(row(page, 'dev').getByRole('checkbox')).toBeVisible()
    expect(state.writes.some((w) => w.path.endsWith('/b3/enable'))).toBe(true)
  })

  test('a missing scope and a partial list are said, with a way to check again', async ({ page }) => {
    await open(page, { issues: [{ binding: 'b1', reason: 'missing_scope', scope: 'channels:read' }, { binding: 'b2', reason: 'partial_list' }] })
    await expect(picker(page).getByTestId('place-issue').first()).toContainText('Add the channels:read scope')
    await expect(picker(page).getByTestId('place-issue').nth(1)).toContainText('could not be read in time')
    await expect(picker(page).getByRole('button', { name: 'Check again' })).toHaveCount(2)
  })

  test('only me offers to verify where the person is not verified, and the answer is saved', async ({ page }) => {
    const state = await open(page)
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    const ops = row(page, 'ops')
    await expect(ops.getByTestId('place-verify')).toContainText('your answers would not be accepted')
    await ops.getByTestId('place-verify-start').click()
    await expect(ops.getByTestId('place-code')).toContainText('482 915')
    await expect(ops.getByTestId('place-me')).toBeVisible({ timeout: 10_000 })
    await ops.getByTestId('place-me').click()
    await expect(ops.getByTestId('place-verify')).toHaveCount(1)
    await expect(ops.getByTestId('place-verify')).not.toContainText('would not be accepted')
    await ops.getByTestId('place-answer-everyone').check()
    await expect(ops).toContainText('Any member can then approve work in your name.')
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page)).toBeHidden()
    expect(places(state).at(-1).body).toEqual({ place: 'ops', answer: 'everyone' })
  })

  test('with no connection, the picker says how to add one and keeps notifications', async ({ page }) => {
    const state = await mockPlaces(page, { bots: [], places: [{ id: 'inbox', name: 'LocalAI notifications', type: 'inbox', state: 'ok', suggested: false, unverified: false, unknown: false, granted: false }] })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await page.getByTestId('choose-places').click()
    const empty = picker(page).getByTestId('place-empty')
    await expect(empty).toContainText('Add a connection first')
    await expect(empty.getByRole('link', { name: 'Add a connection' })).toHaveAttribute('href', /\/app\/chats\/connectors\?tab=messaging/)
    await picker(page).getByRole('checkbox', { name: 'LocalAI notifications' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
    expect(places(state)).toHaveLength(1)
  })

  test('the page shows the last delivery, changes who answers and removes a place', async ({ page }) => {
    const state = await mockPlaces(page, { grants: [grant('ops', { lastDelivery: LAST_OK }), grant('general', { lastDelivery: { at: LAST_OK.at, ok: false, reason: 'is_archived' } })], delegation: 'dlg_x' })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    const ops = page.locator('[data-testid="granted-place"][data-place="ops"]')
    await expect(ops.getByTestId('granted-delivery')).toContainText('Last sent')
    await expect(page.locator('[data-testid="granted-place"][data-place="general"]').getByTestId('granted-delivery')).toContainText('is_archived')
    await ops.getByTestId('granted-manage').click()
    await ops.getByTestId('place-answer-verified').check()
    await expect(ops).toContainText('Answers: Verified people')
    await ops.getByTestId('place-remove').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Remove place' }).click()
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
    expect(places(state).map((w) => w.method)).toEqual(['PUT', 'DELETE'])
  })

  test('a saved channel that is no longer approved is paused until confirmed', async ({ page }) => {
    const state = await mockPlaces(page, {
      delegation: 'dlg_x',
      connections: [{ binding: 'b1', purposes: ['results'], default: false, channels: ['C2'] }],
      channels: [{ binding: 'b1', channel: 'C2', place: 'general' }],
    })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await page.getByTestId('delegation-edit-connection').click()
    const saved = page.getByTestId('saved-channel')
    await expect(saved).toContainText('Paused, confirm again')
    await saved.getByTestId('saved-channel-confirm').click()
    await expect(saved).toHaveCount(0)
    expect(places(state).map((w) => w.body)).toEqual([{ place: 'general', answer: 'me' }])
  })

  test('an add-on opens the picker and reads what was confirmed, or null', async ({ page }) => {
    await mockPlaces(page, { ui: true })
    await page.goto(`/app/addons/${ADDON}/home`)
    await page.getByRole('button', { name: 'Where to send' }).click()
    await picker(page).getByTestId('place-cancel').click()
    await expect(page.getByTestId('picked')).toHaveText('null')
    await page.getByRole('button', { name: 'Where to send' }).click()
    await picker(page).getByRole('radio', { name: '#general · Team Bot' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(page.getByTestId('picked')).toHaveText(JSON.stringify([{ connectionId: 'c-b1', destinationId: 'd-general', name: '#general · Team Bot' }]))
  })
})
