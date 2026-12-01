import { EventEmitter } from 'node:events'
import { expect, it, vi } from 'vitest'
import { createTray } from '../src/main/tray'

const attached = vi.hoisted(() => vi.fn())
vi.mock('electron', () => ({
  Tray: class extends EventEmitter { setContextMenu = attached; setToolTip() {} },
  Menu: { buildFromTemplate: (items: unknown[]) => Object.assign(new EventEmitter(), { items }) },
  nativeImage: { createFromPath: () => ({ resize: () => ({}) }) },
}))
vi.mock('node:child_process', () => ({ execFile: (_cmd: string, _args: string[], _opts: unknown, cb: Function) => cb(null, '(true,)') }))

it('opens the attached menu without waiting and refreshes once on each opening', async () => {
  const onRefresh = vi.fn()
  const t = await createTray({ iconPath: '', statusBarVisible: true, onRefresh, onShow() {}, onQuit() {}, onToggleStatusBar() {} })
  t!.setSnapshotRows(['Old sample'])
  const menu = () => attached.mock.lastCall![0]
  const cached = menu()
  expect(onRefresh).not.toHaveBeenCalled()
  cached.emit('menu-will-show')
  expect(onRefresh).toHaveBeenCalledTimes(1)
  expect(menu()).toBe(cached)
  expect(cached.items).toContainEqual(expect.objectContaining({ label: 'Old sample' }))
  cached.emit('menu-will-close')
  t!.setSnapshotRows(['New sample'])
  expect(menu().items).toContainEqual(expect.objectContaining({ label: 'New sample' }))
  menu().emit('menu-will-show')
  expect(onRefresh).toHaveBeenCalledTimes(2)
})
