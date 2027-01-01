#!/usr/bin/env node
// Packs a theme add-on into the zip that "Install from a file" reads.
//
//   node scripts/addons/theme-zip.mjs <dir with manifest.json> <out dir>
//
// A theme has no executable, so the build of the OCI layouts (package.sh) is
// not needed: the zip holds manifest.json and the digest manifest that
// pkg/addons/zipformat defines (zip-manifest.json, with the sha256 and the
// size of each file). The file is <id>-<version>-any-any.zip. The host checks
// the theme data again when it installs the file; this script only packs.
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { crc32 } from 'node:zlib'

const [dir, out] = process.argv.slice(2)
if (!dir || !out) {
  console.error('usage: theme-zip.mjs <dir with manifest.json> <out dir>')
  process.exit(2)
}
const manifestBytes = readFileSync(join(dir, 'manifest.json'))
const m = JSON.parse(manifestBytes.toString('utf8'))
if (m.kind !== 'theme' || m.executable || m.os !== 'any' || m.arch !== 'any') {
  console.error('manifest.json must have kind "theme", os "any", arch "any" and no executable')
  process.exit(1)
}
const sha = (b) => createHash('sha256').update(b).digest('hex')
const digest = {
  schema: 1, id: m.id, version: m.version, os: m.os, arch: m.arch, executable: '',
  files: [{ path: 'manifest.json', sha256: sha(manifestBytes), size: manifestBytes.length }],
}
const entries = [
  ['zip-manifest.json', Buffer.from(JSON.stringify(digest, null, 2) + '\n')],
  ['manifest.json', manifestBytes],
]

// A zip with stored (uncompressed) entries, fixed time and mode 0644, so the
// same input gives the same bytes.
const DOS_TIME = 0
const DOS_DATE = (0 << 9) | (1 << 5) | 1 // 1980-01-01
const parts = []
const central = []
let offset = 0
for (const [name, data] of entries) {
  const nameBytes = Buffer.from(name)
  const crc = crc32(data)
  const local = Buffer.alloc(30)
  local.writeUInt32LE(0x04034b50, 0)
  local.writeUInt16LE(20, 4)
  local.writeUInt16LE(0, 6)
  local.writeUInt16LE(0, 8)
  local.writeUInt16LE(DOS_TIME, 10)
  local.writeUInt16LE(DOS_DATE, 12)
  local.writeUInt32LE(crc, 14)
  local.writeUInt32LE(data.length, 18)
  local.writeUInt32LE(data.length, 22)
  local.writeUInt16LE(nameBytes.length, 26)
  local.writeUInt16LE(0, 28)
  parts.push(local, nameBytes, data)
  const head = Buffer.alloc(46)
  head.writeUInt32LE(0x02014b50, 0)
  head.writeUInt16LE((3 << 8) | 20, 4) // made by Unix, so the mode below is read
  head.writeUInt16LE(20, 6)
  head.writeUInt16LE(0, 8)
  head.writeUInt16LE(0, 10)
  head.writeUInt16LE(DOS_TIME, 12)
  head.writeUInt16LE(DOS_DATE, 14)
  head.writeUInt32LE(crc, 16)
  head.writeUInt32LE(data.length, 20)
  head.writeUInt32LE(data.length, 24)
  head.writeUInt16LE(nameBytes.length, 28)
  head.writeUInt32LE(((0o100644 << 16) >>> 0), 38)
  head.writeUInt32LE(offset, 42)
  central.push(head, nameBytes)
  offset += 30 + nameBytes.length + data.length
}
const centralBytes = Buffer.concat(central)
const end = Buffer.alloc(22)
end.writeUInt32LE(0x06054b50, 0)
end.writeUInt16LE(entries.length, 8)
end.writeUInt16LE(entries.length, 10)
end.writeUInt32LE(centralBytes.length, 12)
end.writeUInt32LE(offset, 16)
const zip = Buffer.concat([...parts, centralBytes, end])
mkdirSync(out, { recursive: true })
const name = `${m.id}-${m.version}-any-any.zip`
writeFileSync(join(out, name), zip)
console.log(`${join(out, name)}\nsha256=${sha(zip)}\nsize=${zip.length}`)
