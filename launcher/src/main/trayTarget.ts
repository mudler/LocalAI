import type { TraySnapshot } from './traySnapshot'

export interface TrayTarget {
  key: string
  origin: string
  label: string
  state: string
  fetcher?: typeof fetch
}

/** The collector passes paths, never URLs. Don't let a path or redirect move credentials to another host. */
export function metricFetch(origin: string, transport: typeof fetch): typeof fetch {
  return async (path, init) => {
    if (path !== '/system' && path !== '/api/p2p/me/devices') throw new Error('Unknown tray metric')
    // The partition supplies cookies. Never forward caller-supplied credentials or request headers.
    return transport(new URL(path, origin).href, {
      signal: init?.signal, headers: { 'Cache-Control': 'no-store' }, credentials: 'include', redirect: 'error',
    })
  }
}

/** Only watch the selected partition. A login, account switch or logout changes the meaning of cached rows. */
export class TraySelection {
  private origin?: string
  private unwatch?: () => void

  constructor(private snapshot: TraySnapshot, private target: () => TrayTarget,
    private watch: (origin: string, changed: () => void) => () => void) {}

  sync(): void {
    const t = this.target()
    if (t.origin !== this.origin) {
      this.unwatch?.()
      this.origin = t.origin
      this.unwatch = this.watch(t.origin, () => {
        if (this.origin !== t.origin) return
        this.snapshot.invalidate()
        this.sync()
      })
    }
    this.snapshot.select(t.key, t.label, t.state, t.fetcher)
  }

  stop(): void {
    this.origin = undefined
    this.unwatch?.()
    this.snapshot.invalidate()
  }
}
