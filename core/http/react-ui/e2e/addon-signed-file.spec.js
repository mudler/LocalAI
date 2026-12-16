import { test, expect as baseExpect } from '@playwright/test'
import { ADMIN, sessionFor, mockAddons } from './addons-fixtures.js'

// A signed bundle through Install from file. The owner verifies the file and
// states the signer; these specs drive the page against a stand-in for it.

const expect = baseExpect.configure({ timeout: 15_000 })
const shots = process.env.UI_SHOTS_DIR

const ID = 'a'.repeat(32)
const DIGEST = 'sha256:' + 'b'.repeat(64)

const signedView = (over = {}) => ({
  fileId: ID, name: 'fixture-distro.bundle.zip', size: 4096, sha256: 'c'.repeat(64), addonId: 'fixture-distro', title: 'Fixture',
  version: '1.2.3', platform: 'linux/amd64', api: { min: 2, max: 2 }, required: [], optional: [], installed: false, installedVersion: '',
  relation: 'new', source: 'local-file', origin: 'signed file', signed: true, signer: 'builder@example.invalid', issuer: 'https://issuer.invalid',
  libraryId: 'fixture', libraryUrl: 'oci://registry.example/lib:latest', newLibrary: true, ...over,
})

async function open(page, { file = signedView(), failWith = '' } = {}) {
  await page.route('**/api/auth/status', route => route.fulfill({ json: sessionFor(ADMIN, { addons: true }) }))
  await mockAddons(page, { apps: [], installed: [] })
  const seen = { install: [] }
  await page.route(/\/api\/addons\/files(\/[0-9a-f]+)?$/, route => route.request().method() === 'DELETE'
    ? route.fulfill({ status: 204 })
    : route.fulfill({ json: file }))
  await page.route(/\/api\/addons\/host-grants(\/.*)?(\?.*)?$/, route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.replace('/api/addons/host-grants', '') || '/'
    if (path === '/preview') {
      return route.fulfill({ json: { addonId: file.addonId, title: file.title, digest: DIGEST, version: file.version, installed: false, official: false, signer: file.signer,
        revision: 1, nonce: 'nonce-s', requested: { required: [], optional: [] }, canInstall: true, blockedRequired: [], added: [], blanket: { applies: false }, ops: [] } })
    }
    if (path === '/install') {
      seen.install.push({ body: JSON.parse(req.postData()), confirm: req.headers()['x-localai-confirm'] })
      if (failWith) return route.fulfill({ status: 403, json: { error: { type: failWith, code: 403, message: failWith } } })
      return route.fulfill({ json: { payload: { Phase: 'completed', Generation: 1 } } })
    }
    return route.fulfill({ json: { revision: 1, locked: false, blanket: { mode: 'off', includeOptional: false, setBy: 'ui', revision: 0 }, floor: { source: 'file', addons: [] }, deny: { file: {}, ui: {} }, addons: [] } })
  })
  await page.goto('/app/addons')
  await page.getByTestId('install-file-input').setInputFiles({ name: file.name || "fixture.zip", mimeType: 'application/zip', buffer: Buffer.from('PK') })
  return { seen, dialog: page.getByTestId('install-dialog') }
}

test.describe('Install a signed file', () => {
  test('shows the signer and the library address instead of the unsigned notice, and approves the signed digest', async ({ page }) => {
    const { seen, dialog } = await open(page)
    await expect(dialog.getByTestId('install-signer')).toHaveText('builder@example.invalid')
    await expect(dialog.getByTestId('install-library-url')).toHaveText('oci://registry.example/lib:latest')
    await expect(dialog.getByTestId('install-signed')).toContainText('https://issuer.invalid')
    await expect(dialog.getByTestId('install-signed')).toContainText('does not cover the library address')
    await expect(dialog.getByTestId('install-signed')).toContainText('does not have the library fixture')
    await expect(dialog.getByTestId('install-unsigned')).toHaveCount(0)
    await expect(dialog.getByTestId('install-file-facts')).not.toContainText('unsigned')
    if (shots) await page.screenshot({ path: `${shots}/install-signed-file.png` })
    await dialog.getByTestId('install-confirm').click()
    await expect.poll(() => seen.install.length).toBe(1)
    expect(seen.install[0].body).toMatchObject({ sourceId: 'local-file', addonId: 'fixture-distro', version: ID, approve: { digest: DIGEST, nonce: 'nonce-s' } })
    expect(seen.install[0].confirm).toBe('fixture-distro@' + DIGEST)
  })

  test('says that a library the server has is not added', async ({ page }) => {
    const { dialog } = await open(page, { file: signedView({ newLibrary: false }) })
    await expect(dialog.getByTestId('install-signed')).toContainText('already has the library fixture')
  })

  test('says why a file of another identity was refused', async ({ page }) => {
    const { dialog } = await open(page, { failWith: 'identity_changed' })
    await dialog.getByTestId('install-confirm').click()
    await expect(dialog.getByTestId('install-dialog-failed')).toContainText('another library, channel or signer')
  })
})

for (const [reason, question] of [
  ['missing_transparency_entry', 'There is no verified transparency entry. Allow only this file?'],
  ['unknown_authority', 'The file signature matches its contents, but the publisher and log entry could not be verified. Allow only this file?'],
]) test(`requires separate acknowledgement, permissions and install for ${reason}`, async ({page}) => {
  const review = {handle: 'a'.repeat(26), reason, digest:DIGEST, state:'review', expires:new Date(Date.now()+300000).toISOString(), addonId:'fixture-distro', version:'1.2.3', required:['events.emit'], optional:[], credentialHosts:[]}
  const calls = []
  await page.route("**/api/features", route => route.fulfill({json:{addons:true}}))
  await page.route('**/api/addons/files/review',route=>{
    const req = route.request().postDataJSON(); calls.push(req)
    return route.fulfill({ json:{...review,state:req.action==='allow'?'permissions':'installed'} })
  })
  await open(page,{file:{manualReview:review}})
  await expect(page.getByText('Publisher unverified',{exact:true})).toBeVisible()
  await expect(page.getByText(question, {exact:true})).toBeVisible()
  await page.getByRole('button',{name:'Allow this file once'}).click()
  const install = page.getByRole('button',{name:'Confirm install'})
  await expect(install).toBeDisabled()
  await page.getByRole('switch',{name:'events.emit',exact:true}).click()
  await page.getByRole('switch',{name:'Approve these permissions'}).click()
  expect(calls.map(c=>c.action)).toEqual(['allow'])
  await install.click()
  await expect(page.getByText('File already installed.')).toBeVisible()
  expect(calls[1].consent).toEqual({digest:DIGEST,operations:['events.emit'],credentialHosts:[],confirmInstall:true})
})
