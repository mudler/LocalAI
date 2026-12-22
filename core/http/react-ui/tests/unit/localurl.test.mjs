import test from 'node:test'
import assert from 'node:assert/strict'
import { resolveObjectURL } from 'node:buffer'
import { inertBlob, localImageUrl } from '../../src/utils/localUrl.js'

const SVG = '<svg xmlns="http://www.w3.org/2000/svg"><script>alert("é#")</script></svg>'

test('a local SVG image gets a data: address, never a blob: one', async () => {
  for (const type of ['image/svg+xml', 'IMAGE/SVG+XML']) {
    const url = await localImageUrl(new Blob([SVG], { type }))
    assert.ok(url.startsWith('data:image/svg+xml;charset=utf-8,'), url)
    assert.equal(decodeURIComponent(url.slice(url.indexOf(',') + 1)), SVG)
  }
})

test('a local raster image keeps a blob: address of its type', async () => {
  const url = await localImageUrl(new Blob(['x'], { type: 'image/png' }))
  assert.ok(url.startsWith('blob:'), url)
  assert.equal(resolveObjectURL(url).type, 'image/png')
  URL.revokeObjectURL(url)
})

test('a blob a browser would run as a document becomes plain bytes', async () => {
  for (const type of ['image/svg+xml', 'text/html', 'text/html;charset=utf-8', 'application/xhtml+xml', 'text/xml', 'application/xml']) {
    const out = inertBlob(new Blob([SVG], { type }))
    assert.equal(out.type, 'application/octet-stream', type)
    assert.equal(await out.text(), SVG)
  }
  for (const type of ['image/png', 'audio/wav', 'video/mp4', 'application/pdf', 'text/plain', '']) {
    const blob = new Blob(['x'], { type })
    assert.equal(inertBlob(blob), blob, type)
  }
})
