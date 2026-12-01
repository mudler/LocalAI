// SPDX-License-Identifier: MIT
// Server alerts on Android: which saved server the native watcher follows.
// The setting is off until the person turns it on. Only the default server
// is followed, and a P2P server only while this app's forwarder holds its
// address. A removed server loses its alerts and checkpoints; turning the
// setting off clears everything, so turning it on again starts from the inbox
// as it is then and announces no old history.
import type { LauncherConfig } from '@launcher/core/configTypes'
import { resolveLink } from '@launcher/core/notifications'
import type { ServerAlertOpen, ServerAlertsPlugin } from '../plugins/definitions'

/** The config key of the setting. Missing means off: alerts are opt-in on the phone. */
export const SERVER_ALERTS_KEY = 'android_server_alerts'

export function serverAlertsOn(c: LauncherConfig): boolean {
  return c.extra[SERVER_ALERTS_KEY] === true
}

export function withServerAlerts(c: LauncherConfig, on: boolean): LauncherConfig {
  return { ...c, extra: { ...c.extra, [SERVER_ALERTS_KEY]: on } }
}

/** The saved server to follow and where it answers now. */
export interface AlertTarget {
  serverId: string
  origin: string
}

export interface ServerAlertsDeps {
  plugin: ServerAlertsPlugin
  profileOf(origin: string): Promise<string>
  log(message: string, level?: 'info' | 'warn'): void
}

/**
 * Keeps the native watcher in step with the setting, the default server and
 * the saved servers. Plugin calls run one after the other.
 */
export class ServerAlerts {
  private watching: AlertTarget | undefined
  private known: Set<string> | undefined
  private queue: Promise<void> = Promise.resolve()

  constructor(private readonly d: ServerAlertsDeps) {}

  private run(name: string, f: () => Promise<unknown>): Promise<void> {
    this.queue = this.queue.then(() => f().then(() => undefined)).catch((e: unknown) => {
      this.d.log(`alerts: ${name} failed: ${e instanceof Error ? e.message : String(e)}`, 'warn')
    })
    return this.queue
  }

  /**
   * `enabled`: the setting. `target`: the server to follow, or undefined
   * (none, or a P2P server whose forwarder does not listen). `saved`: the ids
   * of every saved server, to notice a removal.
   */
  sync(enabled: boolean, target: AlertTarget | undefined, saved: string[]): Promise<void> {
    const now = new Set(saved)
    const before = this.known
    this.known = now
    if (before) {
      for (const id of before) {
        if (!now.has(id)) void this.run('forgetServer', () => this.d.plugin.forgetServer({ serverId: id }))
      }
    }
    const want = enabled ? target : undefined
    if (want?.serverId === this.watching?.serverId && want?.origin === this.watching?.origin) return this.queue
    this.watching = want
    if (!want) return this.run('unwatch', () => this.d.plugin.unwatch())
    return this.run('watch', async () => this.d.plugin.watch({ ...want, profile: await this.d.profileOf(want.origin) }))
  }

  /** The person turned alerts on: asks for the permission. False when Android will not show them. */
  async enable(): Promise<boolean> {
    try {
      return (await this.d.plugin.requestPermission()).granted
    } catch (e) {
      this.d.log(`alerts: permission request failed: ${e instanceof Error ? e.message : String(e)}`, 'warn')
      return false
    }
  }

  /** The person turned alerts off. */
  disable(): Promise<void> {
    this.watching = undefined
    return this.run('disable', () => this.d.plugin.disable())
  }
}

/**
 * The page a tap opens: the alert's path on the saved server's current
 * origin. undefined when the server is gone or the path leaves the origin.
 */
export function alertUrl(open: Partial<ServerAlertOpen>, servers: { id: string; url: string }[]): { serverId: string; url: string } | undefined {
  if (typeof open.serverId !== 'string' || typeof open.path !== 'string') return undefined
  const r = servers.find((s) => s.id === open.serverId)
  if (!r) return undefined
  const url = resolveLink(r.url, open.path)
  return url ? { serverId: r.id, url } : undefined
}
