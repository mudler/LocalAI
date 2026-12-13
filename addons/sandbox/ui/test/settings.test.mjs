import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { load, here, React, renderToString } from './load.mjs'

const model = async () => (await import('../src/lib/model.js')).settingsModel

const status = (over = {}) => ({
  ok: true, canRun: true, setting: 'auto', active: 'gvisor', hostNotice: false, admin: true, hostConfirmed: false,
  backends: [
    { name: 'kvm', usable: false, reason: '/dev/kvm: permission denied' },
    { name: 'gvisor', usable: true },
    { name: 'host', usable: true },
  ],
  ...over,
})

test('settings: only an administrator gets the settings', async () => {
  const settingsModel = await model()
  assert.equal(settingsModel(status({ admin: false })).hidden, true)
  assert.equal(settingsModel(null).hidden, true)
  assert.equal(settingsModel({ ok: false, error: 'x' }).hidden, true)
  assert.equal(settingsModel(status()).hidden, false)
})

test('settings: the choices are the five backends and the host needs its confirmation', async () => {
  const settingsModel = await model()
  const m = settingsModel(status())
  assert.deepEqual(m.options.map(o => o.value), ['auto', 'gvisor', 'kvm', 'off', 'host'])
  assert.equal(m.needsHostConfirmation, true)
  assert.equal(settingsModel(status({ hostConfirmed: true })).needsHostConfirmation, false)
  assert.equal(settingsModel(status({ setting: 'host', active: 'host', hostConfirmed: true, hostNotice: true })).needsHostConfirmation, false)
})

test('settings: the host notice stays while commands run on the host', async () => {
  const settingsModel = await model()
  assert.equal(settingsModel(status()).hostNotice, false)
  assert.equal(settingsModel(status({ setting: 'host', active: 'host', hostNotice: true, hostConfirmed: true })).hostNotice, true)
})

test('settings: each backend says what is wrong, as text', async () => {
  const settingsModel = await model()
  const m = settingsModel(status())
  const kvm = m.backends.find(b => b.name === 'kvm')
  assert.equal(kvm.usable, false)
  assert.equal(kvm.reason, '/dev/kvm: permission denied')
  assert.equal(m.canRun, true)
  assert.equal(settingsModel(status({ canRun: false, active: '' })).canRun, false)
})

test('settings: the view draws the reasons as text and the warning with the phrase field', async () => {
  const settingsModel = await model()
  const { mod, sdk } = await load()
  const addon = await mod.createAddon(sdk)
  const View = addon.components.SandboxSettingsView
  const m = settingsModel(status({ backends: [{ name: 'kvm', usable: false, reason: '<script>alert(1)</script>' }, { name: 'gvisor', usable: true }, { name: 'host', usable: true }] }))
  const html = renderToString(React.createElement(View, { model: m, draft: 'host', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {} }))
  assert.ok(!html.includes('<script>'), html)
  assert.match(html, /data-testid="sandbox-settings"/)
  assert.match(html, /data-testid="sandbox-host-warning"/)
  assert.match(html, /data-testid="sandbox-host-phrase"/)
  const calm = renderToString(React.createElement(View, { model: m, draft: 'gvisor', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {} }))
  assert.ok(!calm.includes('sandbox-host-warning'), 'the warning shows only when the host is picked')
})

test('settings: the notice is drawn while the host runs the code', async () => {
  const settingsModel = await model()
  const { mod, sdk } = await load()
  const addon = await mod.createAddon(sdk)
  const View = addon.components.SandboxSettingsView
  const m = settingsModel(status({ setting: 'host', active: 'host', hostNotice: true, hostConfirmed: true }))
  const html = renderToString(React.createElement(View, { model: m, draft: 'host', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {} }))
  assert.match(html, /data-testid="sandbox-host-notice"/)
})

test('settings: the slot is declared for the add-on settings section and the component is exported', async () => {
  const { mod, sdk } = await load()
  const addon = await mod.createAddon(sdk)
  assert.equal(typeof addon.components.SandboxSettings, 'function')
  const m = JSON.parse(readFileSync(join(here, '../../manifest.json'), 'utf8'))
  const slot = m.capabilities.ui.slots.find(s => s.slot === 'settings.sections')
  assert.equal(slot.component, 'SandboxSettings')
})

const GVISOR_EOF = 'runsc cannot start a sandbox (check folder /x): runsc run: exit status 128: running container: starting container: cannot read client sync file: waiting for sandbox to start: EOF'

test('settings: only the user-namespace family of the gVisor failure gets the AppArmor hint', async () => {
  const { namespaceFailure, settingsModel: sm } = await import('../src/lib/model.js')
  assert.equal(namespaceFailure(GVISOR_EOF), true)
  assert.equal(namespaceFailure('runsc run: exit status 128'), false)
  assert.equal(namespaceFailure('runsc is missing'), false)
  assert.equal(namespaceFailure(undefined), false)
  const m = sm(status({ backends: [{ name: 'gvisor', usable: false, reason: GVISOR_EOF }, { name: 'kvm', usable: false, reason: GVISOR_EOF }] }))
  assert.equal(m.backends.find(b => b.name === 'gvisor').namespaceHint, true)
  // The same words for another backend are not a gVisor failure.
  assert.equal(m.backends.find(b => b.name === 'kvm').namespaceHint, false)
})

test('settings: the view is drawn with the host kit: rows with a chip, the reason collapsed in a code block, the hint with its docs link', async () => {
  const settingsModel = await model()
  const { mod, sdk } = await load()
  const addon = await mod.createAddon(sdk)
  const View = addon.components.SandboxSettingsView
  const m = settingsModel(status({ active: 'kvm', backends: [{ name: 'kvm', usable: true }, { name: 'gvisor', usable: false, reason: GVISOR_EOF }, { name: 'host', usable: true }] }))
  const html = renderToString(React.createElement(View, { model: m, draft: 'auto', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {} }))
  assert.match(html, /data-kit="Section"/)
  assert.match(html, /data-kit="ListRow"/)
  assert.match(html, /data-testid="sandbox-backend-state"[^>]*>In use</)
  assert.match(html, /<details><summary>Details<\/summary><pre data-kit="Code" data-testid="sandbox-backend-reason">/)
  assert.match(html, /data-testid="sandbox-gvisor-hint"/)
  assert.match(html, /href="https:\/\/localai\.io\/features\/addons\/#the-sandbox-in-the-localai-container"/)
  assert.match(html, /data-kit="Choice"/)
  // No class names the host does not define.
  assert.ok(!/class="btn\b|page-title/.test(html), html)
  const plain = renderToString(React.createElement(View, { model: settingsModel(status()), draft: 'auto', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {} }))
  assert.ok(!plain.includes('sandbox-gvisor-hint'), 'no hint for another reason')
})

test('settings: the macOS virtual machine is listed only where it works or when it is the saved choice', async () => {
  const settingsModel = await model()
  const vz = { name: 'vz', usable: false, reason: 'the Virtualization.framework backend needs macOS on Apple silicon' }
  // A Linux host does not show it.
  const linux = settingsModel(status({ backends: [...status().backends, vz] }))
  assert.equal(linux.backends.some(b => b.name === 'vz'), false)
  assert.deepEqual(linux.options.map(o => o.value), ['auto', 'gvisor', 'kvm', 'off', 'host'])
  // A Mac that can run it shows it, between KVM and Off.
  const mac = settingsModel(status({ active: 'vz', backends: [{ name: 'vz', usable: true }] }))
  assert.deepEqual(mac.options.map(o => o.value), ['auto', 'gvisor', 'kvm', 'vz', 'off', 'host'])
  assert.equal(mac.backends.find(b => b.name === 'vz').usable, true)
  // A saved choice that fails stays visible with its reason.
  const saved = settingsModel(status({ setting: 'vz', active: '', canRun: false, backends: [vz] }))
  assert.equal(saved.backends.find(b => b.name === 'vz').reason, vz.reason)
  assert.ok(saved.options.some(o => o.value === 'vz'))
})

test('settings: the start limit and its range come from the status', async () => {
  const settingsModel = await model()
  const m = settingsModel(status({ startLimit: { minutes: 12, min: 1, max: 25, default: 10 } }))
  assert.deepEqual(m.startLimit, { minutes: 12, min: 1, max: 25, default: 10 })
  assert.equal(settingsModel(status()).startLimit, null)
  assert.equal(settingsModel(status({ startLimit: { minutes: 'x' } })).startLimit, null)
})

test('settings: only a whole number of minutes in the range can be saved as the start limit', async () => {
  const { parseStartLimit } = await import('../src/lib/model.js')
  const range = { minutes: 10, min: 1, max: 25, default: 10 }
  assert.equal(parseStartLimit('20', range), 20)
  assert.equal(parseStartLimit(' 25 ', range), 25)
  for (const bad of ['', '0', '26', '2.5', '-3', 'ten', '1e1']) assert.equal(parseStartLimit(bad, range), null, bad)
})

test('settings: the view draws the start limit field with its range', async () => {
  const settingsModel = await model()
  const { mod, sdk } = await load()
  const addon = await mod.createAddon(sdk)
  const View = addon.components.SandboxSettingsView
  const m = settingsModel(status({ startLimit: { minutes: 10, min: 1, max: 25, default: 10 } }))
  const html = renderToString(React.createElement(View, { model: m, draft: 'auto', phrase: '', limit: '99', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {}, onLimit() {}, onSaveLimit() {} }))
  assert.match(html, /data-testid="sandbox-start-limit"/)
  assert.match(html, /From 1 to 25 minutes\. The default is 10\./)
  assert.match(html, /disabled=""[^>]*data-testid="sandbox-start-limit-save"|data-testid="sandbox-start-limit-save"[^>]*disabled/)
})

test('settings: the shared files are shown only for a backend that can share', async () => {
  const settingsModel = await model()
  assert.equal(settingsModel(status()).sharedBase, null)
  assert.equal(settingsModel(status({ sharedBase: { supported: false, enabled: true } })).sharedBase, null)
  const sharedBase = { supported: true, enabled: true, chosen: true, shared: 2, copied: 1, fallback: '<b>no room</b>' }
  const m = settingsModel(status({ sharedBase }))
  assert.deepEqual(m.sharedBase, { enabled: true, chosen: true, shared: 2, copied: 1, fallback: '<b>no room</b>' })
  const { mod, sdk } = await load()
  const View = (await mod.createAddon(sdk)).components.SandboxSettingsView
  const html = renderToString(React.createElement(View, { model: m, draft: 'auto', phrase: '', busy: false, error: '', onDraft() {}, onPhrase() {}, onSave() {}, onShare() {} }))
  assert.match(html, /data-testid="sandbox-share-toggle"/)
  assert.match(html, /2 shared, 1 with their own copy/)
  assert.ok(!html.includes('<b>no room'), html)
})
