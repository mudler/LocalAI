// Main-process only. Keep display strings, never the server's raw payload or device identities.
const unavailable = 'Server unavailable'
const signIn = 'Sign in required'
type Reading = { value: string } | { error: string }
type Target = { key: string; label: string; state: string; fetcher?: typeof fetch }
const maxBytes = 512 * 1024

function menuText(text: string): string {
  const chars = Array.from(text.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, ' ').trim())
  return chars.length > 48 ? chars.slice(0, 47).join('') + '…' : chars.join('')
}

function models(data: unknown): string {
  const list = (data as { loaded_models?: unknown })?.loaded_models
  if (!Array.isArray(list) || !list.every(m => typeof m?.id === 'string' && menuText(m.id))) throw Error()
  if (!list.length) return 'No models loaded'
  const names = list.slice(0, 2).map(m => menuText(m.id))
  if (list.length > 2) names.push(`+${list.length - 2} more`)
  return `Loaded models (${list.length}): ${names.join(', ')}`
}

function devices(data: unknown): string {
  const list = (data as { devices?: unknown })?.devices
  if (!Array.isArray(list) || !list.every(d => typeof d?.online === 'boolean')) throw Error()
  return `P2P online: ${list.filter(d => d.online).length}`
}

async function readMetric(fetcher: typeof fetch, path: string, parse: (body: unknown) => string, signal: AbortSignal): Promise<Reading> {
  try {
    const res = await fetcher(path, { signal, redirect: 'error', headers: { 'Cache-Control': 'no-store' } })
    if (!res.ok || !res.body || Number(res.headers.get('content-length')) > maxBytes) {
      void res.body?.cancel().catch(() => {})
      return { error: res.status === 401 ? signIn : res.status === 403 && path === '/system' ? 'Admin access required' : unavailable }
    }
    const reader = res.body.getReader()
    const chunks: Uint8Array[] = []
    let bytes = 0
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      bytes += value.byteLength
      if (bytes > maxBytes) {
        void reader.cancel().catch(() => {})
        return { error: unavailable }
      }
      chunks.push(value)
    }
    return { value: parse(JSON.parse(Buffer.concat(chunks).toString('utf8'))) }
  } catch {
    return { error: unavailable }
  }
}

function checkedAt(date: Date): string {
  const two = (n: number) => String(n).padStart(2, '0')
  // A native menu can stay attached across midnight without an event to rebuild it.
  return `${two(date.getHours())}:${two(date.getMinutes())} (${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())})`
}

export class TraySnapshot {
  private target?: Target
  private pending?: AbortController
  private readings: string[] = []
  private checked?: Date
  private stale = false

  constructor(private publish: (rows: string[]) => void, private now = () => new Date()) {}

  private show(): void {
    const t = this.target
    const last = this.checked ? `Last checked: ${checkedAt(this.checked)}`
      : this.readings.length ? 'Last checked: no complete sample' : 'Not checked yet'
    this.publish(t ? [`${menuText(t.label)} · ${t.state}`, ...this.readings,
      this.stale && this.readings.length ? `${last} · stale` : last] : [])
  }

  invalidate(): void {
    this.pending?.abort()
    this.pending = undefined
    this.target = undefined
    this.checked = undefined
    this.readings = []
    this.stale = false
    this.show()
  }

  select(key: string, label: string, state: string, fetcher?: typeof fetch): void {
    const prior = this.target
    const changed = prior?.key !== key || !!prior.fetcher !== !!fetcher
    if (changed) this.invalidate()
    this.target = { key, label, state, fetcher }
    if (changed || prior.label !== label || prior.state !== state) this.show()
    if (changed && fetcher) void this.refresh()
  }

  resume(): void {
    this.pending?.abort()
    this.pending = undefined
    this.stale = true
    this.show()
  }

  async refresh(): Promise<void> {
    const fetcher = this.target?.fetcher
    if (!fetcher || this.pending) return
    const request = new AbortController()
    this.pending = request
    const signal = AbortSignal.any([request.signal, AbortSignal.timeout(5000)])
    const [model, p2p] = await Promise.all([
      readMetric(fetcher, '/system', models, signal),
      readMetric(fetcher, '/api/p2p/me/devices', devices, signal),
    ])
    if (this.pending !== request) return // Includes A → B → A and a restarted local process.
    this.pending = undefined
    this.readings = ['value' in model ? model.value : model.error,
      'value' in p2p ? p2p.value : `P2P online: ${p2p.error === signIn ? signIn : 'unavailable'}`]
    if ('value' in model && 'value' in p2p) {
      this.checked = this.now()
      this.stale = false
    } else {
      this.stale = this.checked !== undefined
      // Date successful partial results without moving the last complete check time.
      if ('value' in model || 'value' in p2p) this.readings['value' in model ? 0 : 1] += ` · ${checkedAt(this.now())}`
    }
    this.show()
  }
}
