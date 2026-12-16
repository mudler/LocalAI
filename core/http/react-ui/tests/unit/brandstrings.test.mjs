// The strings of the home, sign-in, first-run and chat screens that name the
// product take the instance name, so a rebranded instance says its own name.
import test from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const locales = join(dirname(fileURLToPath(import.meta.url)), '../../public/locales')
const KEYS = {
  home: ['assistant.title', 'assistant.description', 'assistant.tooltip', 'assistant.chatTitle', 'wizard.steps.step5Title', 'wizard.steps.step5Body',
    'connect.subtitle', 'slash.settings.desc', 'notice.loadFailedTitle', 'notice.addonsOffAdmin', 'remoteSetup.step1Body',
    'notice.setupDownBody', 'notice.setupOpenBody'],
  addons: ['setupPage.bar'],
  chat: ['header.manageModeTooltip', 'settings.manageModeOn', 'empty.manageTitle', 'slash.assistant.desc', 'assistant.chatTitle',
    'live.setup.description', 'privacy.level.local.summary', 'privacy.reason.clientTools', 'privacy.reason.adminTools'],
  auth: ['login.resetLead'],
  common: ['share.disabled.text', 'share.everyoneHelp'],
  chats: ['tools.builtin.localai_client', 'tools.builtin.localai_admin', 'tools.consent.body'],
  workspace: ['discovery.ex.title', 'discovery.help.examplesShown', 'discovery.help.examplesHidden'],
}

for (const [ns, keys] of Object.entries(KEYS)) {
  test(`brand strings: ${ns} takes the instance name in every locale`, () => {
    const wrong = []
    for (const lng of readdirSync(locales)) {
      const doc = JSON.parse(readFileSync(join(locales, lng, `${ns}.json`), 'utf8'))
      for (const key of keys) {
        const value = key.split('.').reduce((o, k) => o?.[k], doc)
        if (lng === 'en') assert.ok(value?.includes('{{appName}}'), `en ${key}: ${value}`)
        if (value?.includes('LocalAI')) wrong.push(`${lng} ${key}`)
      }
    }
    assert.deepEqual(wrong, [])
  })
}
