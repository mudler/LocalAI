import { test, expect } from './coverage-fixtures.js'
import { ADDON, BOTS, mockPlaces, grant, LAST_OK } from './places-fixtures.js'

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
      ['PUT', { place: 'ops', answer: 'me', receives: true }, ADDON],
      ['PUT', { place: 'inbox', answer: 'me', receives: true }, ADDON],
    ])
    await expect(page.getByTestId('granted-place')).toHaveCount(2)
    await expect(page.getByTestId('setup-rail')).toContainText('#ops · Team Bot')
  })

  test('places the add-on has are listed apart, without a checkbox, and are not suggested', async ({ page }) => {
    const state = await open(page, { grants: [grant('ops', { receives: true })], delegation: 'dlg_x' })
    await expect(picker(page).getByTestId('place-group-added')).toContainText('#ops · Team Bot')
    await expect(picker(page).getByTestId('place-group-suggested')).toHaveCount(0)
    await expect(row(page, 'ops').getByRole('checkbox')).toHaveCount(0)
    await expect(picker(page).getByTestId('place-confirm')).toBeDisabled()
    await picker(page).getByRole('checkbox', { name: '#general · Team Bot' }).check()
    await expect(picker(page).getByTestId('place-consent')).not.toContainText('#ops')
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page)).toBeHidden()
    expect(places(state).map((w) => w.body.place)).toEqual(['general'])
  })

  test('a place that only the add-on asked for can be added by the person, and keeps who answers', async ({ page }) => {
    const state = await open(page, { grants: [grant('ops', { answer: 'everyone', receives: false })], delegation: 'dlg_x' })
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page)).toBeHidden()
    expect(places(state).map((w) => w.body)).toEqual([{ place: 'ops', answer: 'everyone', receives: true }])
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
    await expect(row(page, 'ops').getByTestId('place-test-result')).toContainText('The bot is not in the channel')
    await expect(row(page, 'ops').getByTestId('place-test-result')).not.toContainText('not_in_channel')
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
    expect(places(state).at(-1).body).toEqual({ place: 'ops', answer: 'everyone', receives: true })
  })

  test('with no connection, the picker says how to add one and keeps notifications', async ({ page }) => {
    const state = await mockPlaces(page, { bots: [], places: [{ id: 'inbox', name: 'LocalAI notifications', type: 'inbox', state: 'ok', suggested: false, unverified: false, unknown: false, granted: false }] })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await page.getByTestId('choose-places').click()
    const empty = picker(page).getByTestId('place-empty')
    await expect(empty).toContainText('Choose LocalAI notifications, or add a connection to use a chat.')
    await expect(empty.getByRole('link', { name: 'Add a connection' })).toHaveAttribute('href', /\/app\/chats\/connectors\?tab=messaging/)
    await picker(page).getByRole('checkbox', { name: 'LocalAI notifications' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
    expect(places(state)).toHaveLength(1)
  })

  test('the page shows the last delivery, changes who answers and removes a place', async ({ page }) => {
    const state = await mockPlaces(page, { grants: [grant('ops', { lastDelivery: LAST_OK }), grant('general', { lastDelivery: { at: LAST_OK.at, ok: false, reason: 'is_archived', error: 'The channel is archived' } })], delegation: 'dlg_x' })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    const ops = page.locator('[data-testid="granted-place"][data-place="ops"]')
    await expect(ops.getByTestId('granted-delivery')).toContainText('Last sent')
    await expect(page.locator('[data-testid="granted-place"][data-place="general"]').getByTestId('granted-delivery')).toContainText('The channel is archived')
    await ops.getByTestId('granted-manage').click()
    await ops.getByTestId('place-answer-verified').check()
    await expect(ops).toContainText('Answers: Verified people')
    await ops.getByTestId('place-remove').click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Remove place' }).click()
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
    expect(places(state).map((w) => w.method)).toEqual(['PUT', 'DELETE'])
    // A change of who answers adds nothing.
    expect(places(state)[0].body).toEqual({ place: 'ops', answer: 'verified' })
  })

  test('a paused channel is a row of its own, confirmed or removed at once', async ({ page }) => {
    const state = await mockPlaces(page, {
      delegation: 'dlg_x',
      connections: [{ binding: 'b1', purposes: ['results'], default: false, channels: ['C2', 'C3'] }],
      channels: [{ binding: 'b1', channel: 'C2', place: 'general' }, { binding: 'b1', channel: 'C3', place: 'nine' }],
    })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    const paused = page.getByTestId('paused-place')
    await expect(paused).toHaveCount(2)
    await expect(paused.first()).toContainText('Paused, confirm again')
    await expect(page.getByTestId('granted-empty')).toHaveCount(0)
    await expect(page.getByTestId('advanced')).not.toHaveAttribute('open', '')
    // The notice speaks of places, not of a second list, and leads to them.
    await expect(page.getByText('A channel on Team Bot is paused')).toBeVisible()
    await expect(page.getByText('saved channels')).toHaveCount(0)
    // The notice asks for no button that a row may not have, and the rail says
    // paused, never a bare channel ID.
    await expect(page.getByTestId('setup-attention')).not.toContainText('Confirm it again')
    const rail = page.getByTestId('setup-rail')
    await expect(rail).toContainText('(paused)')
    await expect(rail).not.toContainText('unavailable')
    await expect(rail).not.toContainText(/\bC[23]\b/)
    await page.getByRole('button', { name: 'Review' }).click()
    await expect(page.getByTestId('advanced')).not.toHaveAttribute('open', '')
    await paused.filter({ hasText: 'C3' }).getByTestId('paused-remove').click()
    await expect(paused).toHaveCount(1)
    await paused.getByTestId('paused-confirm').click()
    await expect(paused).toHaveCount(0)
    await expect(page.getByTestId('granted-place')).toContainText('#general · Team Bot')
    // What was confirmed is a place now, and no longer a paused channel.
    await expect(rail).not.toContainText('paused')
    expect(places(state).map((w) => [w.method, w.path.split('/places')[1]])).toEqual([['DELETE', '/channels'], ['PUT', '']])
    // Confirming keeps what the channel got before. It does not add the place.
    expect(places(state)[1].body).toEqual({ place: 'general', answer: 'me' })
  })

  test('confirming a paused channel on the page does not add the place', async ({ page }) => {
    const state = await mockPlaces(page, {
      delegation: 'dlg_x',
      connections: [{ binding: 'b1', purposes: ['results'], default: false, channels: ['C2'] }],
      channels: [{ binding: 'b1', channel: 'C2', place: 'general' }],
    })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await page.getByTestId('paused-confirm').click()
    await expect(page.getByTestId('paused-place')).toHaveCount(0)
    expect(places(state).map((w) => w.body)).toEqual([{ place: 'general', answer: 'me' }])
  })

  test('default delivery is under Advanced, open only when a connection delivers by default', async ({ page }) => {
    await mockPlaces(page, { delegation: 'dlg_x', grants: [grant('ops')], connections: [{ binding: 'b1', purposes: ['results'], default: true, channels: [] }] })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await expect(page.getByTestId('advanced')).toHaveAttribute('open', '')
    const rail = page.getByTestId('setup-rail')
    await expect(rail.locator('[data-line="places"]')).toContainText('#ops · Team Bot. Results on Team Bot')
    await expect(rail.locator('[data-line="binding"]')).toHaveCount(0)
  })

  test('the rail tells a place that only the settings of the add-on name from a default one', async ({ page }) => {
    await mockPlaces(page, { delegation: 'dlg_x', grants: [grant('ops'), grant('general', { receives: false })] })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    const line = page.getByTestId('setup-rail').locator('[data-line="places"]')
    await expect(line).toContainText('#ops · Team Bot. Only where its settings name them: #general · Team Bot')
    await expect(page.locator('[data-testid="granted-place"][data-place="general"]').getByTestId('granted-no-default')).toBeVisible()
  })

  test('with no default connection, Advanced is closed and opens on demand', async ({ page }) => {
    await mockPlaces(page)
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await expect(page.getByTestId('advanced')).toBeVisible()
    await expect(page.getByTestId('delegation-binding')).toBeHidden()
    await page.getByTestId('advanced').locator('summary').click()
    await expect(page.getByTestId('delegation-binding')).toBeVisible()
  })

  test('the action that fixes an unavailable place is there on a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await open(page)
    await expect(row(page, 'dev').getByTestId('place-turn-on')).toBeVisible()
    await row(page, 'dev').getByTestId('place-turn-on').scrollIntoViewIfNeeded()
    await expect(row(page, 'dev').getByTestId('place-turn-on')).toBeInViewport({ ratio: 1 })
    const phone = await page.context().newPage()
    await phone.setViewportSize({ width: 390, height: 844 })
    await mockPlaces(phone, { grants: [grant('dev', { state: 'unavailable', reason: 'off' })], delegation: 'dlg_x' })
    await phone.goto(`/app/addons/${ADDON}?tab=setup`)
    const granted = phone.locator('[data-testid="granted-place"][data-place="dev"]')
    await expect(granted.getByRole('button', { name: 'Turn on' })).toBeInViewport()
    await phone.close()
  })

  test('a removed add-on and a lost permission each have something to do', async ({ page }) => {
    await mockPlaces(page, { delegation: 'dlg_x', grants: [grant('ops', { state: 'unavailable', reason: 'addon_off' }), grant('general', { state: 'unavailable', reason: 'no_access' })] })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await expect(page.locator('[data-testid="granted-place"][data-place="ops"]').getByRole('link', { name: 'Turn on the add-on' })).toHaveAttribute('href', /detail=bridge/)
    await expect(page.locator('[data-testid="granted-place"][data-place="general"]').getByRole('button', { name: 'Check again' })).toBeVisible()
  })

  test('a failed refresh is said over what is shown', async ({ page }) => {
    await mockPlaces(page, { delegation: 'dlg_x', grants: [grant('ops')], failGetAfter: 1 })
    await page.goto(`/app/addons/${ADDON}?tab=setup`)
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await expect(page.getByTestId('places-stale')).toContainText('Places unavailable')
    await expect(page.getByTestId('granted-place')).toHaveCount(1)
  })

  test('Verified people with nobody verified warns', async ({ page }) => {
    await open(page, { bots: BOTS.map((b) => ({ ...b, verified: 0 })) })
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await row(page, 'ops').getByTestId('place-answer-verified').check()
    await expect(row(page, 'ops').getByTestId('place-verify')).toContainText('Nobody is verified on Team Bot')
  })

  test('verifying does not start from a list that could not be read', async ({ page }) => {
    const state = await open(page, { connectorsFail: true })
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await row(page, 'ops').getByTestId('place-verify-start').click()
    await expect(row(page, 'ops').getByTestId('place-verify')).toContainText('Connections unavailable')
    await expect(row(page, 'ops').getByTestId('place-code')).toHaveCount(0)
    expect(state.paired).toEqual([])
  })

  test('a save that fails partway says so in the footer and stops', async ({ page }) => {
    const state = await open(page, { failPutAfter: 1 })
    for (const name of ['#ops · Team Bot', '#general · Team Bot', 'Your chat · Team Bot']) await picker(page).getByRole('checkbox', { name }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page).locator('.dk-sheet-foot').getByTestId('place-error')).toContainText('The store is unavailable')
    expect(places(state)).toHaveLength(2)
  })

  test('an add-on opens the picker and reads what was confirmed, or null', async ({ page }) => {
    const state = await mockPlaces(page, { ui: true })
    await page.goto(`/app/addons/${ADDON}/home`)
    await page.getByRole('button', { name: 'Where to send' }).click()
    await picker(page).getByTestId('place-cancel').click()
    await expect(page.getByTestId('picked')).toHaveText('null')
    await page.getByRole('button', { name: 'Where to send' }).click()
    await picker(page).getByRole('radio', { name: '#general · Team Bot' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(page.getByTestId('picked')).toHaveText(JSON.stringify([{ connectionId: 'c-b1', destinationId: 'd-general', name: '#general · Team Bot' }]))
    expect(places(state).map((w) => w.body)).toEqual([{ place: 'general', answer: 'me' }])
  })

  test('a current target that cannot be picked is kept, and the add-on cannot remove grants', async ({ page }) => {
    await mockPlaces(page, { ui: true, delegation: 'dlg_x', grants: [grant('dev', { state: 'unavailable', reason: 'off' })], current: [{ connectionId: 'c-b3', destinationId: 'd-dev' }] })
    await page.goto(`/app/addons/${ADDON}/home`)
    await page.getByRole('button', { name: 'Where to send' }).click()
    await expect(row(page, 'dev').getByRole('checkbox')).toBeChecked()
    await expect(picker(page).getByTestId('place-remove')).toHaveCount(0)
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await expect(picker(page).getByTestId('place-remove')).toHaveCount(0)
    await picker(page).getByTestId('place-confirm').click()
    await expect(page.getByTestId('picked')).toContainText('"destinationId":"d-dev"')
    await expect(page.getByTestId('picked')).toContainText('"destinationId":"d-ops"')
  })

  test('what was saved is returned when the person cancels after a failure', async ({ page }) => {
    await mockPlaces(page, { ui: true, current: [], failPutAfter: 1 })
    await page.goto(`/app/addons/${ADDON}/home`)
    await page.getByRole('button', { name: 'Where to send' }).click()
    await picker(page).getByRole('checkbox', { name: '#ops · Team Bot' }).check()
    await picker(page).getByRole('checkbox', { name: '#general · Team Bot' }).check()
    await picker(page).getByTestId('place-confirm').click()
    await expect(picker(page).getByTestId('place-error')).toBeVisible()
    await picker(page).getByTestId('place-cancel').click()
    await expect(page.getByTestId('picked')).toContainText('d-ops')
    await expect(page.getByTestId('picked')).not.toContainText('d-general')
  })
})
