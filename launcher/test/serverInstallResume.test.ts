// The server binary download: retry, resume with a Range request, and the
// rules that keep a partial file from being mixed with another build.
import fs from 'node:fs'
import http from 'node:http'
import net from 'node:net'
import path from 'node:path'
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { ServerInstaller, nodeInstallFs, type InstallDeps } from '../src/main/serverInstall'
import type { ReleaseInfo } from '../src/main/updateProvider'
import { bin, cleanupRigs, installOld, ls, makeRig, sha, type Rig } from './serverInstallHarness'

const NAME = 'local-ai-v3.1.0-linux-amd64'
const SUMS = 'LocalAI-v3.1.0-checksums.txt'

/** A release server whose binary download can be cut, refused or changed. */
class FlakyServer {
  body = bin('3.1.0')
  /** What the checksum file says. Defaults to the hash of `body`. */
  sum?: string
  etag = '"build-1"'
  ignoreRange = false
  /** Bytes to send before the connection is destroyed, one entry per binary request; undefined sends all. */
  cuts: (number | undefined)[] = []
  cutAll?: number
  /** Status codes to answer instead of the file, one per binary request. */
  statuses: number[] = []
  /** Runs before each binary request is answered. */
  onBinary?: (n: number) => void
  /** The Range header of each binary request. */
  ranges: (string | undefined)[] = []
  private server = http.createServer((req, res) => this.handle(req, res))
  port = 0

  async start(): Promise<void> {
    await new Promise<void>((r) => this.server.listen(0, '127.0.0.1', r))
    this.port = (this.server.address() as net.AddressInfo).port
  }
  stop(): void {
    this.server.closeAllConnections()
    this.server.close()
  }
  reset(): void {
    this.body = bin('3.1.0')
    this.sum = undefined
    this.etag = '"build-1"'
    this.ignoreRange = false
    this.cuts = []
    this.cutAll = undefined
    this.statuses = []
    this.onBinary = undefined
    this.ranges = []
  }

  private handle(req: http.IncomingMessage, res: http.ServerResponse): void {
    if (req.url?.endsWith(SUMS)) return void res.end(`${this.sum ?? sha(this.body)}  ${NAME}\n`)
    this.ranges.push(req.headers.range)
    const n = this.ranges.length
    this.onBinary?.(n)
    const status = this.statuses.shift()
    if (status) return void res.writeHead(status).end()
    const m = /^bytes=(\d+)-$/.exec(req.headers.range ?? '')
    const from = m && !this.ignoreRange ? Number(m[1]) : 0
    if (from >= this.body.length) return void res.writeHead(416, { 'content-range': `bytes */${this.body.length}` }).end()
    const part = this.body.subarray(from)
    res.writeHead(from ? 206 : 200, {
      'content-length': String(part.length),
      etag: this.etag,
      ...(from ? { 'content-range': `bytes ${from}-${this.body.length - 1}/${this.body.length}` } : {}),
    })
    const cut = this.cuts.length ? this.cuts.shift() : this.cutAll
    if (cut === undefined || cut >= part.length) return void res.end(part)
    res.flushHeaders()
    res.write(part.subarray(0, cut), () => setTimeout(() => res.destroy(), 20))
  }

  release(): ReleaseInfo {
    const base = `http://127.0.0.1:${this.port}`
    return { tag: 'v3.1.0', version: '3.1.0', prerelease: false, assets: [{ name: NAME, url: `${base}/${NAME}` }, { name: SUMS, url: `${base}/${SUMS}` }] }
  }
}

const srv = new FlakyServer()
beforeAll(() => srv.start())
beforeEach(() => srv.reset())
afterAll(() => {
  srv.stop()
  cleanupRigs()
})

const rigFor = (over: Partial<InstallDeps> = {}) => makeRig(srv.release(), over)
const install = (rig: Rig) => new ServerInstaller(rig.deps).install({ allowPrerelease: false })
const parts = (rig: Rig) => ls(rig.downloadDir).filter((f) => f.endsWith('.part'))
const partFile = (rig: Rig, hash = sha(srv.body)) => path.join(rig.downloadDir, `${NAME}.${hash}.part`)
const sizeOf = (f: string) => fs.statSync(f).size
const DONE = { kind: 'done', version: '3.1.0', adopted: false }

describe('download: retry and resume', () => {
  it('resumes a dropped transfer with a Range request and installs the exact file', async () => {
    srv.cuts = [1000, 1500]
    const rig = rigFor()
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([undefined, 'bytes=1000-', 'bytes=2500-'])
    expect(fs.readFileSync(rig.target).equals(srv.body)).toBe(true)
    expect(ls(rig.downloadDir)).toEqual([])
  })

  it('keeps going past the attempt limit while every attempt makes progress', async () => {
    srv.cutAll = 300
    const rig = rigFor()
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges.length).toBe(Math.ceil(srv.body.length / 300))
  })

  it('gives up after five attempts without progress, with growing waits, and keeps the partial', async () => {
    srv.cuts = [1000]
    srv.cutAll = 0
    const rig = rigFor()
    const end = await install(rig)
    expect(end).toMatchObject({ kind: 'failed', reason: 'network' })
    // The first attempt made progress; five more did not.
    expect(srv.ranges.length).toBe(6)
    expect(rig.sleeps).toEqual([1000, 2000, 4000, 8000, 16000])
    expect(sizeOf(partFile(rig))).toBe(1000)
  })

  it('does not count a restart from zero as progress', async () => {
    srv.ignoreRange = true
    srv.cutAll = 1000
    const rig = rigFor()
    expect(await install(rig)).toMatchObject({ kind: 'failed', reason: 'network' })
    expect(srv.ranges.length).toBe(6)
  })

  it('names the cause of the failure in the message', async () => {
    srv.cutAll = 0
    const end = await install(rigFor())
    expect(end).toMatchObject({ kind: 'failed', message: expect.stringMatching(/terminated \(.*(UND_ERR_SOCKET|ECONNRESET)/) })
  })

  it('logs each retry', async () => {
    srv.cuts = [1000]
    const lines: string[] = []
    expect(await install(rigFor({ log: (m) => lines.push(m) }))).toEqual(DONE)
    expect(lines).toHaveLength(1)
    expect(lines[0]).toMatch(/retry/)
  })

  it('retries a server error and does not retry a missing file', async () => {
    srv.statuses = [503, 429]
    expect(await install(rigFor())).toEqual(DONE)
    expect(srv.ranges.length).toBe(3)

    srv.reset()
    srv.statuses = [404]
    expect(await install(rigFor())).toMatchObject({ kind: 'failed', reason: 'network' })
    expect(srv.ranges.length).toBe(1)
  })

  it('a later run resumes the partial that a failed run left', async () => {
    srv.cuts = [1000]
    srv.cutAll = 0
    const rig = rigFor()
    await install(rig)
    srv.cutAll = undefined
    srv.ranges = []
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual(['bytes=1000-'])
    expect(ls(rig.downloadDir)).toEqual([])
  })

  it('starts again when the server ignores the range', async () => {
    srv.cuts = [1000]
    srv.onBinary = (n) => (srv.ignoreRange = n > 1)
    const rig = rigFor()
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([undefined, 'bytes=1000-'])
    expect(fs.readFileSync(rig.target).equals(srv.body)).toBe(true)
  })

  it('starts again after a 416', async () => {
    const rig = rigFor()
    fs.mkdirSync(rig.downloadDir, { recursive: true })
    fs.writeFileSync(partFile(rig), Buffer.alloc(srv.body.length + 10))
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([`bytes=${srv.body.length + 10}-`, undefined])
  })

  it('verifies a complete partial without downloading it again', async () => {
    const rig = rigFor()
    fs.mkdirSync(rig.downloadDir, { recursive: true })
    fs.writeFileSync(partFile(rig), srv.body)
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([`bytes=${srv.body.length}-`])
  })
})

describe('download: two builds are never mixed', () => {
  async function leavePartial(rig: Rig): Promise<void> {
    srv.cuts = [1000]
    srv.cutAll = 0
    await install(rig)
    srv.cutAll = undefined
    srv.ranges = []
  }

  it('drops the partial of an earlier build when the checksum changed', async () => {
    const rig = rigFor()
    await leavePartial(rig)
    const old = partFile(rig)
    srv.body = bin('3.1.0', 'REBUILT')
    srv.etag = '"build-2"'
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([undefined])
    expect(fs.existsSync(old)).toBe(false)
    expect(fs.readFileSync(rig.target).equals(srv.body)).toBe(true)
  })

  it.each(['etag', 'size'] as const)('discards the partial when the %s of the file changes under the same URL', async (what) => {
    const rig = rigFor()
    const first = sha(srv.body)
    srv.sum = first
    srv.cuts = [1000]
    srv.onBinary = (n) => {
      if (n !== 2) return
      if (what === 'etag') srv.etag = '"build-2"'
      else srv.body = Buffer.concat([srv.body, Buffer.alloc(100)])
    }
    const end = await install(rig)
    // The resumed answer is thrown away and the file is fetched from the start.
    expect(srv.ranges).toEqual([undefined, 'bytes=1000-', undefined])
    if (what === 'etag') expect(end).toEqual(DONE)
    else {
      expect(end).toMatchObject({ kind: 'failed', reason: 'checksum-mismatch' })
      expect(ls(rig.downloadDir)).toEqual([])
    }
  })

  it('discards the partial on a checksum mismatch', async () => {
    srv.sum = sha(Buffer.from('other'))
    const rig = rigFor()
    expect(await install(rig)).toMatchObject({ kind: 'failed', reason: 'checksum-mismatch' })
    expect(ls(rig.downloadDir)).toEqual([])
  })
})

describe('download: what stays on disk', () => {
  it('removes partial files of other builds and assets', async () => {
    const rig = rigFor()
    fs.mkdirSync(rig.downloadDir, { recursive: true })
    for (const f of [`${NAME}.part`, `${NAME}.${'a'.repeat(64)}.part`, `${NAME}.${'a'.repeat(64)}.part.json`, 'local-ai-master-linux-amd64.part']) {
      fs.writeFileSync(path.join(rig.downloadDir, f), 'old')
    }
    fs.writeFileSync(path.join(rig.downloadDir, 'unrelated.txt'), 'keep')
    expect(await install(rig)).toEqual(DONE)
    expect(ls(rig.downloadDir)).toEqual(['unrelated.txt'])
  })

  it('removes partial files when the server is already up to date', async () => {
    const rig = rigFor()
    installOld(rig, '3.1.0')
    fs.mkdirSync(rig.downloadDir, { recursive: true })
    fs.writeFileSync(path.join(rig.downloadDir, `${NAME}.part`), 'old')
    expect(await install(rig)).toMatchObject({ kind: 'up-to-date' })
    expect(parts(rig)).toEqual([])
  })

  it('keeps the verified download when the server started in the meantime, and does not fetch it again', async () => {
    const rig = rigFor()
    installOld(rig, '3.0.0')
    srv.onBinary = () => (rig.supervisor.state = 'ready')
    expect(await install(rig)).toMatchObject({ kind: 'failed', reason: 'supervisor-busy' })
    expect(sizeOf(partFile(rig))).toBe(srv.body.length)
    srv.onBinary = undefined
    srv.ranges = []
    rig.supervisor.state = 'stopped'
    expect(await install(rig)).toEqual(DONE)
    expect(srv.ranges).toEqual([`bytes=${srv.body.length}-`])
  })

  it.each(['ENOSPC', 'EACCES'])('does not retry and removes the partial on %s', async (code) => {
    const rig = rigFor()
    rig.deps.fs = {
      ...nodeInstallFs,
      openWriter: async (p, append) => {
        const w = await nodeInstallFs.openWriter(p, append)
        return { write: async () => Promise.reject(Object.assign(new Error(code), { code })), close: () => w.close() }
      },
    }
    expect(await install(rig)).toMatchObject({ kind: 'failed', reason: code === 'ENOSPC' ? 'disk-full' : 'permission' })
    expect(srv.ranges.length).toBe(1)
    expect(ls(rig.downloadDir)).toEqual([])
  })
})

describe('download: cancel', () => {
  /** Cancels while the installer waits before a retry. */
  async function cancelInBackoff(o?: { keepPartial?: boolean }) {
    srv.cutAll = 1000
    let waiting!: () => void
    const inBackoff = new Promise<void>((r) => (waiting = r))
    const rig = rigFor({ sleep: () => (waiting(), new Promise<void>(() => {})) })
    const inst = new ServerInstaller(rig.deps)
    const run = inst.install({ allowPrerelease: false })
    await inBackoff
    expect(inst.cancel(o)).toBe(true)
    expect(await run).toMatchObject({ kind: 'failed', reason: 'cancelled' })
    return rig
  }

  it('by the user removes the partial', async () => {
    expect(ls((await cancelInBackoff()).downloadDir)).toEqual([])
  })

  it('at shutdown keeps the partial for the next start', async () => {
    const rig = await cancelInBackoff({ keepPartial: true })
    expect(sizeOf(partFile(rig))).toBe(1000)
  })
})
