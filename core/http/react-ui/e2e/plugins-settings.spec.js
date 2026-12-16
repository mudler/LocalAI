import { test, expect } from './coverage-fixtures.js'
import { INSTALLED, stubPlugins } from './plugins-fixtures.js'

// The userConfig of a plugin: turning it on asks for the values, a secret is
// write only, the final address shows before Save and goes back with it, and
// a new host needs the secret again.

const OPTIONS = [
  { key: 'address', type: 'string', title: 'Server address', required: true },
  { key: 'token', type: 'string', title: 'API token', required: true, sensitive: true },
]

async function stubSettings(page) {
  const installed = [{ ...INSTALLED[0], enabled: false, needsSetup: true }]
  const api = await stubPlugins(page, { installs: installed })
  const mine = { config: {}, secretsSet: [], origin: '', enabled: false }
  const puts = []
  const answer = (config) => {
    const address = `${config.address || '${user_config.address}'}/mcp`
    const origin = config.address ? new URL(config.address).origin : ''
    const confirmed = origin && origin === mine.origin
    return {
      install: 'in-text', enabled: mine.enabled, needsReenable: false, config: mine.config, secretsSet: mine.secretsSet,
      needsSetup: !confirmed,
      servers: [{ name: 'ctl', address, secrets: ['token'], state: confirmed ? 'ready' : 'needs_setup', reenter: confirmed ? [] : mine.secretsSet }],
    }
  }
  await page.route(/\/api\/plugins\/installs\/in-text$/, (route) => route.fulfill({
    json: { ...installed[0], model: { name: 'ctl', userConfig: OPTIONS }, files: [], codeReasons: [], codeFiles: [], skipped: [] },
  }))
  await page.route(/\/api\/plugins\/installs\/in-text\/me$/, (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: answer(mine.config) })
    const body = route.request().postDataJSON()
    if (body.dryRun) return route.fulfill({ json: answer(body.config) })
    puts.push(body)
    if (body.enabled !== undefined) {
      mine.enabled = body.enabled
      installed[0].enabled = body.enabled
      api.installs[0].enabled = body.enabled
    }
    if (body.config) {
      mine.config = body.config
      mine.origin = new URL(body.config.address).origin
      if (body.secrets?.token) mine.secretsSet = ['token']
      api.installs[0].needsSetup = false
    }
    return route.fulfill({ json: answer(mine.config) })
  })
  return { puts }
}

test.describe('Plugin settings', () => {
  test('turning on asks for the values and saves what was shown', async ({ page }) => {
    const { puts } = await stubSettings(page)
    await page.goto('/app/addons?tab=plugins&view=installed')
    await page.getByTestId('plugin-row-switch').click()
    const sheet = page.getByTestId('plugin-settings')
    await expect(sheet).toBeVisible()
    await expect(sheet.getByTestId('plugin-settings-needs-setup')).toBeVisible()
    const save = sheet.getByTestId('plugin-settings-save')
    await expect(save).toBeDisabled()
    await sheet.getByTestId('plugin-settings-field').fill('https://ctl.example.com')
    const token = sheet.getByTestId('plugin-settings-secret-token')
    await expect(token).toHaveAttribute('type', 'password')
    await token.fill('tok-123456')
    await expect(sheet.getByTestId('plugin-settings-address')).toContainText('https://ctl.example.com/mcp')
    await expect(sheet.getByTestId('plugin-settings-address')).toContainText('Sends: API token')
    await save.click()
    await expect(sheet.getByTestId('plugin-settings-saved')).toBeVisible()
    expect(puts.at(-1)).toEqual({
      config: { address: 'https://ctl.example.com' },
      secrets: { token: 'tok-123456' },
      addresses: { ctl: 'https://ctl.example.com/mcp' },
    })
    // The value is not shown again.
    await expect(token).toHaveValue('')
    await expect(token).toHaveAttribute('placeholder', 'Saved. Leave empty to keep it.')

    // Another host: the saved secret is asked again before Save.
    await sheet.getByTestId('plugin-settings-field').fill('https://other.example.net')
    await expect(sheet.getByTestId('plugin-settings-reenter-token')).toBeVisible()
    await expect(save).toBeDisabled()
    await token.fill('tok-654321')
    await expect(save).toBeEnabled()
  })

  test('a plugin that is on and waits for values says so on its row', async ({ page }) => {
    const installed = [{ ...INSTALLED[0], enabled: true, needsSetup: true }]
    await stubPlugins(page, { installs: installed })
    await page.goto('/app/addons?tab=plugins&view=installed')
    await expect(page.getByTestId('plugin-row-state')).toHaveText('Needs setup')
    await expect(page.getByTestId('plugin-row-setup')).toBeVisible()
  })
})
