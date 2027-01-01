// @vitest-environment jsdom
// The server settings pages: runtime settings apply at once, startup settings
// wait in the pending bar, and nothing marks a value without a reason.
import { fireEvent, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { FakeState } from '../../src/renderer/dev/fakeBridge'
import { called, renderShell, screen, settle } from './render'

async function open(tab: string, edit?: (s: FakeState) => void) {
  const b = await renderShell('settings', { edit })
  fireEvent.click(screen.getByRole('button', { name: 'Menu' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Settings' }))
  await settle()
  fireEvent.click(screen.getByRole('tab', { name: tab }))
  await settle()
  return b
}
const row = (flag: string) => document.querySelector<HTMLElement>(`[data-setting="${flag}"]`)!
const group = (name: string) => fireEvent.click(screen.getByRole('button', { name: new RegExp(name) }))
const saved = (b: Awaited<ReturnType<typeof open>>) => called(b, 'saveServerSettings').map((c) => c.args[0])

describe('server settings pages', () => {
  it('saves a runtime setting as soon as it is chosen, with no restart', async () => {
    const b = await open('Memory and speed')
    const input = within(row('max-active-backends')).getByRole('textbox')
    fireEvent.change(input, { target: { value: '2' } })
    expect(saved(b)).toEqual([])
    fireEvent.blur(input)
    await settle()
    expect(saved(b)).toEqual([{ 'max-active-backends': '2' }])
    expect(screen.queryByTestId('settings-apply')).toBeNull()
    expect(screen.getByText('Applied: Models loaded at once')).toBeTruthy()
  })

  it('holds a startup setting until Apply, and shows it in the review', async () => {
    const b = await open('Sign-in')
    fireEvent.click(within(row('auth-enabled')).getByRole('switch'))
    expect(saved(b)).toEqual([])
    expect(screen.getByText('1 change needs a restart')).toBeTruthy()
    expect(within(row('auth-enabled')).getByText('After restart')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(within(screen.getByTestId('review-sheet')).getByText('Require sign-in')).toBeTruthy()
    fireEvent.keyDown(screen.getByTestId('review-sheet'), { key: 'Escape' })
    fireEvent.click(screen.getByTestId('settings-apply'))
    await settle()
    expect(saved(b)).toEqual([{ 'auth-enabled': 'true' }])
    expect(called(b, 'restart')).toHaveLength(1)
  })

  it('blocks Apply while a value is wrong or a partner is missing', async () => {
    await open('Access')
    group('HTTPS with your own certificate')
    fireEvent.change(within(row('tls-cert')).getByRole('textbox'), { target: { value: '/etc/cert.pem' } })
    expect(within(row('tls-cert')).getByRole('alert').textContent).toBe('Also set “Private key file”.')
    expect((screen.getByTestId('settings-apply') as HTMLButtonElement).disabled).toBe(true)
  })

  it('never shows a saved credential and keeps advanced groups folded', async () => {
    await open('Sign-in', (s) => void (s.serverSettings = { secretsSet: ['smtp-password'] }))
    expect(row('smtp-password')).toBeNull()
    group('Email for invites')
    expect((within(row('smtp-password')).getByRole('textbox') as HTMLInputElement).value).toBe('••••••••••••')
  })

  it('marks a value the environment sets as read-only, and only that one', async () => {
    await open('Memory and speed', (s) => void (s.serverSettings = { locked: { 'context-size': { by: 'system', value: '4096' } } }))
    expect((within(row('context-size')).getByRole('textbox') as HTMLInputElement).disabled).toBe(true)
    expect(screen.getAllByText('Set by the system environment')).toHaveLength(1)
  })

  it('shows only the owner note for an owner-locked setting, with no switch', async () => {
    await open('Add-ons', (s) => void (s.serverSettings = { locked: { 'auto-upgrade-addons': { by: 'owner' } } }))
    expect(within(row('auto-upgrade-addons')).queryByRole('switch')).toBeNull()
    expect(within(row('auto-upgrade-addons')).getByText('Managed by the add-on owner. Change it in the web app, under Settings → Add-ons, signed in as an administrator.')).toBeTruthy()
  })

  it('keeps the switch and saves the add-on update setting when the owner does not hold it', async () => {
    const b = await open('Add-ons')
    fireEvent.click(within(row('auto-upgrade-addons')).getByRole('switch'))
    await settle()
    expect(saved(b)).toEqual([{ 'auto-upgrade-addons': 'true' }])
  })

  it('warns about a choice with a safety cost', async () => {
    await open('Chats and agents')
    fireEvent.click(within(row('chats-host-exec')).getByRole('radio', { name: 'Always' }))
    await settle()
    expect(screen.getByText('Commands run with your files and network. There is no sandbox.')).toBeTruthy()
  })

  it('finds settings by plain words and by variable name, and names what has none', async () => {
    await open('Access')
    const search = screen.getByRole('searchbox', { name: 'Search settings' })
    fireEvent.change(search, { target: { value: 'LOCALAI_CONTEXT_SIZE' } })
    expect(row('context-size')).toBeTruthy()
    fireEvent.change(search, { target: { value: 'nats' } })
    expect(screen.getByText('LOCALAI_NATS_URL')).toBeTruthy()
  })

  it('shows the equivalent command line', async () => {
    const b = await open('Access')
    fireEvent.click(screen.getByRole('button', { name: 'Command line' }))
    await settle()
    expect(called(b, 'previewServerCommand')).toHaveLength(1)
    expect(within(screen.getByTestId('command-sheet')).getAllByLabelText('Equivalent command line').some((e) => e.textContent?.includes('local-ai run'))).toBe(true)
  })
})

describe('finding your way in the settings', () => {
  it('goes to the search with "/" and Ctrl+K, and Escape clears it', async () => {
    await open('Access')
    const search = screen.getByRole('searchbox', { name: 'Search settings' })
    fireEvent.keyDown(document.body, { key: '/' })
    expect(document.activeElement).toBe(search)
    ;(search as HTMLInputElement).blur()
    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })
    expect(document.activeElement).toBe(search)
    fireEvent.change(search, { target: { value: 'memory' } })
    fireEvent.keyDown(search, { key: 'Escape' })
    expect((search as HTMLInputElement).value).toBe('')
  })

  it('opens the section of a search result', async () => {
    await open('Access')
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search settings' }), { target: { value: 'context size' } })
    fireEvent.click(screen.getByRole('button', { name: 'Open Memory and speed' }))
    expect(screen.getByRole('tab', { name: 'Memory and speed' }).getAttribute('aria-selected')).toBe('true')
    expect(row('context-size').contains(document.activeElement)).toBe(true)
  })

  it('marks the section with a problem and leads to it from the pending bar', async () => {
    await open('Access')
    group('HTTPS with your own certificate')
    fireEvent.change(within(row('tls-cert')).getByRole('textbox'), { target: { value: '/etc/cert.pem' } })
    expect(screen.getByRole('tab', { name: 'Access' }).getAttribute('aria-description')).toBe('1 to fix')
    fireEvent.click(screen.getByRole('tab', { name: 'Storage' }))
    fireEvent.click(screen.getByRole('button', { name: 'Fix Certificate file' }))
    expect(screen.getByRole('tab', { name: 'Access' }).getAttribute('aria-selected')).toBe('true')
    expect(row('tls-cert').contains(document.activeElement)).toBe(true)
  })

  it('lists every option and leads to its setting', async () => {
    await open('All options')
    expect(screen.getByTestId('coverage-summary').textContent).toMatch(/\d+ of \d+ server options/)
    expect(screen.getByText('LOCALAI_NATS_URL')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /Memory and speed › Default context size/ }))
    expect(row('context-size')).toBeTruthy()
  })

  it('sends a variable that has a setting to that setting', async () => {
    await open('Environment variables')
    fireEvent.click(screen.getByRole('button', { name: 'Add variable' }))
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'LOCALAI_CONTEXT_SIZE' } })
    fireEvent.click(screen.getByRole('button', { name: /Memory and speed › Default context size/ }))
    expect(row('context-size')).toBeTruthy()
  })
})
