// Derives the glyph of an add-on (ui/glyph.png) from its tile icon
// (ui/icon.png). The tile icon is a white mark on a rounded square of one
// colour. The glyph is the same mark as a white shape on a transparent
// canvas, so the host can draw it in the colour of the text around it (a CSS
// mask in the chat composer). The alpha of a pixel is how close its colour is
// to white compared with the tile colour, so anti-aliased edges stay smooth,
// and the tile itself becomes fully transparent.
//
// Usage: node glyph.mjs <addons dir> [id ...]
// Writes <addons dir>/<id>/ui/glyph.png for each add-on that commits
// ui/icon.png, or only for the listed add-ons.
import { fileURLToPath } from 'node:url'
import { join, resolve } from 'node:path'
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { inflateSync } from 'node:zlib'
import { encodePNG } from './uibuild.mjs'

// The generated tiles draw their glyph on a 24 unit grid of 6 px per unit,
// centred on the 256 px canvas (the square from 56 to 200), and the brand
// marks sit in about the same square. The glyph keeps one fixed square, a
// little larger so strokes on the grid edge are not cut, for every add-on:
// the glyphs then share one scale and margin, like an icon set.
export const GLYPH_BOX = { x: 48, y: 48, size: 160 }

// Decodes an 8-bit RGBA, non-interlaced PNG, the format of the committed
// icons, into { width, height, data } with four bytes per pixel.
export function decodePNG(buf) {
  if (!buf.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))) throw new Error('not a PNG')
  let at = 8
  let width = 0, height = 0
  const idat = []
  while (at < buf.length) {
    const len = buf.readUInt32BE(at)
    const type = buf.toString('latin1', at + 4, at + 8)
    const body = buf.subarray(at + 8, at + 8 + len)
    if (type === 'IHDR') {
      width = body.readUInt32BE(0)
      height = body.readUInt32BE(4)
      if (body[8] !== 8 || body[9] !== 6 || body[12] !== 0) throw new Error('only 8-bit RGBA PNGs without interlace are supported')
    } else if (type === 'IDAT') {
      idat.push(body)
    } else if (type === 'IEND') {
      break
    }
    at += 12 + len
  }
  const raw = inflateSync(Buffer.concat(idat))
  const stride = width * 4
  const data = Buffer.alloc(height * stride)
  for (let y = 0; y < height; y++) {
    const filter = raw[y * (stride + 1)]
    const line = raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1))
    for (let x = 0; x < stride; x++) {
      const a = x >= 4 ? data[y * stride + x - 4] : 0
      const b = y > 0 ? data[(y - 1) * stride + x] : 0
      const c = x >= 4 && y > 0 ? data[(y - 1) * stride + x - 4] : 0
      let v = line[x]
      if (filter === 1) v += a
      else if (filter === 2) v += b
      else if (filter === 3) v += (a + b) >> 1
      else if (filter === 4) {
        const p = a + b - c
        const pa = Math.abs(p - a), pb = Math.abs(p - b), pc = Math.abs(p - c)
        v += pa <= pb && pa <= pc ? a : pb <= pc ? b : c
      } else if (filter !== 0) throw new Error(`unknown PNG filter ${filter}`)
      data[y * stride + x] = v & 0xff
    }
  }
  return { width, height, data }
}

// The tile colour: the most common colour of the opaque pixels that are not
// close to white.
export function tileColour({ data }) {
  const count = new Map()
  for (let i = 0; i < data.length; i += 4) {
    if (data[i + 3] !== 255) continue
    const [r, g, b] = [data[i], data[i + 1], data[i + 2]]
    if (r > 230 && g > 230 && b > 230) continue
    const key = (r << 16) | (g << 8) | b
    count.set(key, (count.get(key) || 0) + 1)
  }
  let best = 0, colour = 0
  for (const [key, n] of count) if (n > best) { best = n; colour = key }
  if (best === 0) throw new Error('the icon has no tile colour')
  return [colour >> 16, (colour >> 8) & 0xff, colour & 0xff]
}

// glyphFromIcon returns the PNG bytes of the glyph of a tile icon.
export function glyphFromIcon(png, box = GLYPH_BOX) {
  const img = decodePNG(png)
  if (box.x + box.size > img.width || box.y + box.size > img.height) throw new Error('the icon is smaller than the glyph box')
  const tile = tileColour(img)
  const d = tile.map((c) => 255 - c)
  const norm = d[0] * d[0] + d[1] * d[1] + d[2] * d[2]
  const out = Buffer.alloc(box.size * box.size * 4)
  for (let y = 0; y < img.height; y++) {
    for (let x = 0; x < img.width; x++) {
      const i = (y * img.width + x) * 4
      // Project the colour on the line from the tile colour to white.
      let t = 0
      for (let k = 0; k < 3; k++) t += (img.data[i + k] - tile[k]) * d[k]
      const alpha = Math.round(Math.max(0, Math.min(1, t / norm)) * img.data[i + 3])
      const bx = x - box.x, by = y - box.y
      if (bx < 0 || by < 0 || bx >= box.size || by >= box.size) {
        // A mark that leaves the box would be cut: refuse it.
        if (alpha > 16) throw new Error(`the mark reaches pixel ${x},${y}, outside the glyph box`)
        continue
      }
      const o = (by * box.size + bx) * 4
      out[o] = out[o + 1] = out[o + 2] = 255
      out[o + 3] = alpha
    }
  }
  return encodePNG(box.size, box.size, out)
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [dir, ...ids] = process.argv.slice(2)
  if (!dir) {
    console.error('usage: node glyph.mjs <addons dir> [id ...]')
    process.exit(2)
  }
  const root = resolve(dir)
  const list = ids.length > 0 ? ids : readdirSync(root).filter((id) => existsSync(join(root, id, 'ui/icon.png')))
  for (const id of list) {
    const glyph = glyphFromIcon(readFileSync(join(root, id, 'ui/icon.png')))
    writeFileSync(join(root, id, 'ui/glyph.png'), glyph)
    console.log(`wrote ${id}/ui/glyph.png`)
  }
}
