// Main-process only. Keep display strings, never the server's raw payload or worker identities.
const unavailable = 'Server unavailable'
const signIn = 'Sign in required'
type Reading = { value: string } | { error: string }
type Target = { key: string; label: string; state: string; remote: boolean; fetcher?: typeof fetch }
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

function workers(data: unknown): string {
  if (!Array.isArray(data) || !data.every(n => typeof n?.status === 'string' && n.status.trim())) throw Error()
  return `Workers: ${data.filter(n => n.status === 'healthy').length} healthy / ${data.length} registered`
}

function discard(res: Response): void {
  void res.body?.cancel().catch(() => {})
}

async function boundedJSON(res: Response): Promise<unknown> {
  if (!res.body || Number(res.headers.get('content-length')) > maxBytes) {
    discard(res)
    throw Error()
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
      throw Error()
    }
    chunks.push(value)
  }
  return JSON.parse(Buffer.concat(chunks).toString('utf8'))
}

function httpError(status: number): string {
  return status === 401 ? signIn : status === 403 ? 'Admin access required' : unavailable
}

async function readMetric(fetcher: typeof fetch, path: '/system' | '/api/nodes', signal: AbortSignal): Promise<Reading | undefined> {
  try {
    const res = await fetcher(path, { signal })
    if (!res.ok) {
      // Standalone servers do not register the node admin routes.
      if (path === '/api/nodes' && res.status === 503) {
        const body = await boundedJSON(res) as { error?: unknown } | null
        if (body?.error === 'distributed mode not enabled') return undefined
      } else {
        discard(res)
        if (path === '/api/nodes' && res.status === 404) return undefined
      }
      return { error: httpError(res.status) }
    }
    const body = await boundedJSON(res)
    return { value: path === '/system' ? models(body) : workers(body) }
  } catch {
    return { error: unavailable }
  }
}

async function remoteState(fetcher: typeof fetch, signal: AbortSignal): Promise<string> {
  try {
    const health = await fetcher('/healthz', { signal })
    discard(health)
    if (!health.ok) return httpError(health.status)
    const ready = await fetcher('/readyz', { signal })
    if (ready.status === 503) {
      const body = await boundedJSON(ready) as { status?: unknown } | null
      if (body?.status === 'starting') return 'Starting'
      if (body?.status === 'draining') return 'Draining'
      return 'Not ready'
    }
    discard(ready)
    return ready.ok ? 'Ready' : httpError(ready.status)
  } catch {
    return unavailable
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
  private probedState?: string
  private readings: string[] = []
  private checked?: Date
  private stale = false

  constructor(private publish: (rows: string[]) => void, private now = () => new Date()) {}

  private show(): void {
    const t = this.target
    const last = this.checked ? `Last checked: ${checkedAt(this.checked)}`
      : this.readings.length || this.probedState ? 'Last checked: no complete sample' : 'Not checked yet'
    this.publish(t ? [`${menuText(t.label)} · ${this.probedState ?? t.state}`, ...this.readings,
      this.stale && (this.probedState || this.readings.length) ? `${last} · stale` : last] : [])
  }

  invalidate(): void {
    this.pending?.abort()
    this.pending = undefined
    this.target = undefined
    this.probedState = undefined
    this.checked = undefined
    this.readings = []
    this.stale = false
    this.show()
  }

  select(key: string, label: string, state: string, fetcher?: typeof fetch, remote = false): void {
    const prior = this.target
    const changed = prior?.key !== key || !!prior.fetcher !== !!fetcher || prior.remote !== remote
    if (changed) this.invalidate()
    this.target = { key, label, state, fetcher, remote }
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
    const state = this.target?.remote ? await remoteState(fetcher, signal) : undefined
    if (state) {
      if (this.pending !== request) return
      if (state !== 'Ready') {
        this.probedState = state
        this.pending = undefined
        this.readings = []
        this.stale = this.checked !== undefined
        this.show()
        return
      }
    }
    const results = await Promise.all([
      readMetric(fetcher, '/system', signal),
      readMetric(fetcher, '/api/nodes', signal),
    ])
    if (this.pending !== request) return // Includes A → B → A and a restarted local process.
    this.pending = undefined
    this.probedState = state
    const complete = results.every(r => !r || 'value' in r)
    const now = this.now()
    this.readings = results.flatMap((r, index) => {
      if (!r) return []
      if ('value' in r) return [complete ? r.value : `${r.value} · ${checkedAt(now)}`]
      return [index === 0 ? r.error : `Workers: ${r.error === unavailable ? 'unavailable' : r.error}`]
    })
    if (complete) this.checked = now
    this.stale = !complete && this.checked !== undefined
    this.show()
  }
}
