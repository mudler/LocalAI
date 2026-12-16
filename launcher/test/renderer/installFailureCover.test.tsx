// @vitest-environment jsdom
// A failed install or check puts the progress screen in the shell's base area.
// The main process owns the WebUI view that sits over that area, so it must be
// told that a shell screen covers it. Otherwise the view hides the failure and
// takes the clicks meant for the shell.
import { act, fireEvent, render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { App } from '../../src/renderer/App'
import { fakeBridge, webuiView } from '../../src/renderer/dev/fakeBridge'
import { fixture } from '../../src/renderer/dev/fixtures'
import type { WebuiViewState } from '../../src/shared/types'
import { called, NOW, renderShell, screen, settle } from './render'

describe('failed install over a running server', () => {
  it('asks the main process to keep the WebUI view under the progress screen', async () => {
    const b = await renderShell('install-failed')
    expect(screen.getByRole('heading', { name: 'The last install did not finish' })).toBeTruthy()
    expect(called(b, 'setShellScreen').at(-1)?.args).toEqual(['install'])
  })

  it('lets the WebUI view back once the failure is closed', async () => {
    const b = await renderShell('install-failed')
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    await settle()
    expect(called(b, 'setShellScreen').at(-1)?.args).toEqual([null])
  })

  it('asks again when the main process drops the cover, as a server switch does', async () => {
    const b = fakeBridge(fixture('install-failed', NOW))
    let push: ((v: WebuiViewState) => void) | undefined
    const on = b.onWebui!
    b.onWebui = (cb) => {
      push = cb
      return on(cb)
    }
    render(<App bridge={b} now={NOW} />)
    await settle()
    const before = called(b, 'setShellScreen').length
    await act(async () => push?.(webuiView({ screen: 'install' })))
    await act(async () => push?.(webuiView({ screen: null })))
    await settle()
    expect(called(b, 'setShellScreen').length).toBeGreaterThan(before)
    expect(called(b, 'setShellScreen').at(-1)?.args).toEqual(['install'])
  })
})
