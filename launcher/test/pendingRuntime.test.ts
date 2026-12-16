import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { PendingRuntime } from '../src/main/runtimeSettings'

const dirs: string[] = []
const file = () => {
  const d = fs.mkdtempSync(path.join(os.tmpdir(), 'pending-'))
  dirs.push(d)
  return path.join(d, 'runtime-pending.json')
}
afterEach(() => dirs.splice(0).forEach((d) => fs.rmSync(d, { recursive: true, force: true })))

describe('runtime changes that wait for the server', () => {
  it('survive a quit of the app, including a removal', async () => {
    const f = file()
    await new PendingRuntime(f).add({ threads: 4, context_size: undefined })
    const again = new PendingRuntime(f).get()
    expect(again).toEqual({ threads: 4, context_size: undefined })
    expect('context_size' in again).toBe(true)
    expect(fs.statSync(f).mode & 0o777).toBe(process.platform === 'win32' ? fs.statSync(f).mode & 0o777 : 0o600)
  })

  it('are forgotten once sent, but not when a newer value replaced the sent one', async () => {
    const f = file()
    const p = new PendingRuntime(f)
    await p.add({ threads: 4, f16: true })
    await p.add({ threads: 8 })
    await p.done({ threads: 4, f16: true })
    expect(p.get()).toEqual({ threads: 8 })
    await p.done({ threads: 8 })
    expect(fs.existsSync(f)).toBe(false)
  })
})
