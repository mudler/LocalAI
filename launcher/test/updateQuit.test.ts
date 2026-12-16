import { describe, expect, it } from 'vitest'
import { quitAndInstallUpdate } from '../src/main/updateQuit'
import { decideClose } from '../src/main/trayPolicy'

/** A fake app whose window close handler follows the real policy, with a tray. */
function fakeApp(opts: { installThrows?: boolean } = {}) {
  const state = { quitRequested: false, windowClosed: false, calls: [] as string[] }
  return {
    state,
    deps: {
      beforeQuit: async () => { state.calls.push('beforeQuit') },
      markQuitting: () => { state.quitRequested = true; state.calls.push('mark') },
      clearQuitting: () => { state.quitRequested = false; state.calls.push('clear') },
      quitAndInstall: () => {
        state.calls.push('quitAndInstall')
        if (opts.installThrows) throw new Error('install failed')
        // Squirrel.Mac closes every window and installs once they are gone.
        state.windowClosed = decideClose({ trayCreated: true, serverRunning: false, quitRequested: state.quitRequested }) === 'quit'
      },
    },
  }
}

describe('quitAndInstallUpdate', () => {
  it('lets the window close so the installer can run, with a tray', async () => {
    const a = fakeApp()
    await quitAndInstallUpdate(a.deps)
    expect(a.state.windowClosed).toBe(true)
    expect(a.state.calls).toEqual(['beforeQuit', 'mark', 'quitAndInstall'])
  })

  it('resets the quitting flag when the install throws', async () => {
    const a = fakeApp({ installThrows: true })
    await expect(quitAndInstallUpdate(a.deps)).rejects.toThrow('install failed')
    expect(a.state.quitRequested).toBe(false)
  })
})
