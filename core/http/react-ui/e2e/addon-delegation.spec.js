import { test, expect } from './coverage-fixtures.js'
import { ADMIN, installedAddon, sessionFor, mockAddons } from './addons-fixtures.js'

// The details of an add-on that asks to act for the person: they pick one of
// their connections and a model, save, and can stop it. The API is stubbed.

async function setup(page, { delegable = ['delegation.get', 'connector.notify', 'connector.actions', 'model.chat'] } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN) }))
  await mockAddons(page, {
    apps: [{ ...installedAddon({ id: 'notes', title: 'Notes' }), delegable }],
    installed: [installedAddon({ id: 'notes', title: 'Notes' })],
  })
  await page.route('**/v1/models', route => route.fulfill({ json: { object: 'list', data: [{ id: 'qwen3-8b' }, { id: 'gemma-4b' }] } }))
  const state = { delegation: '', binding: '', model: '', writes: [] }
  const view = () => ({
    asks: delegable, delegation: state.delegation, binding: state.binding, model: state.model,
    bindings: [{ id: 'b1', kind: 'telegram', name: 'My bot', enabled: true, notifyChat: true, buttons: true },
      { id: 'b2', kind: 'slack', name: 'Work', enabled: true, notifyChat: false, buttons: true }],
  })
  await page.route('**/api/addons/notes/delegation', route => {
    const req = route.request()
    if (req.method() === 'GET') return route.fulfill({ json: view() })
    state.writes.push({ method: req.method(), confirm: req.headers()['x-localai-confirm'], body: req.postDataJSON?.() })
    if (req.method() === 'DELETE') Object.assign(state, { delegation: '', binding: '', model: '' })
    else Object.assign(state, { delegation: 'dlg_aaaaaaaaaaaaaaaaaaaa', ...req.postDataJSON() })
    return route.fulfill({ json: view() })
  })
  await page.goto('/app/addons?detail=notes')
  return state
}

test.describe('What a person delegates to an add-on', () => {
  test('picks a connection and a model, saves with the own-session header, and stops', async ({ page }) => {
    const state = await setup(page)
    const section = page.getByTestId('app-delegation')
    await expect(section).toBeVisible()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    await page.getByTestId('delegation-binding').selectOption('b2')
    await expect(page.getByTestId('delegation-binding-note')).toBeVisible()
    await page.getByTestId('delegation-binding').selectOption('b1')
    await expect(page.getByTestId('delegation-binding-note')).toHaveCount(0)
    await page.getByTestId('delegation-model').selectOption('qwen3-8b')
    await page.getByTestId('delegation-save').click()
    await expect(page.getByTestId('delegation-saved')).toBeVisible()
    expect(state.writes[0]).toEqual({ method: 'PUT', confirm: 'notes', body: { binding: 'b1', model: 'qwen3-8b' } })
    await page.getByTestId('delegation-stop').click()
    await expect(page.getByTestId('delegation-stop')).toHaveCount(0)
    expect(state.writes[1].method).toBe('DELETE')
    expect(state.writes[1].confirm).toBe('notes')
    await expect(page.getByTestId('delegation-binding')).toHaveValue('')
  })

  test('offers only what the add-on asks for', async ({ page }) => {
    await setup(page, { delegable: ['model.chat'] })
    await expect(page.getByTestId('delegation-model')).toBeVisible()
    await expect(page.getByTestId('delegation-binding')).toHaveCount(0)
  })
})
