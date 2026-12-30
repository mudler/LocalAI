// The gallery simulator page: when an entry needs its base config pasted.
import test from 'node:test'
import assert from 'node:assert/strict'

const { isLoopbackURL, entryURLs, needsBaseConfig } = await import('../../src/utils/gallerySimulator.js')

test('loopback addresses are recognised, external ones are not', () => {
  for (const u of ['http://localhost:8080/c.yaml', 'http://127.0.0.1/c.yaml', 'https://[::1]:9/c.yaml', 'http://0.0.0.0/c.yaml', 'http://user@localhost/c.yaml'])
    assert.equal(isLoopbackURL(u), true, u)
  for (const u of ['https://example.com/c.yaml', 'github:mudler/LocalAI/gallery/chatml.yaml@master', 'http://localhost.example.com/c.yaml', '', undefined])
    assert.equal(isLoopbackURL(u), false, String(u))
})

test('the url of a YAML entry, of a list and of JSON are found; urls: and file uri are not', () => {
  const yaml = 'name: a\nurls:\n  - http://localhost/x\nurl: "http://127.0.0.1:1/c.yaml"\nfiles:\n  - uri: http://localhost/f\n'
  assert.deepEqual(entryURLs(yaml), ['http://127.0.0.1:1/c.yaml'])
  assert.deepEqual(entryURLs('- name: a\n  url: github:x/y/z.yaml\n- name: b\n  url: http://localhost/b.yaml'), ['github:x/y/z.yaml', 'http://localhost/b.yaml'])
  assert.deepEqual(entryURLs('{\n  "name": "a",\n  "url": "http://localhost/a.yaml",\n}'), ['http://localhost/a.yaml'])
})

test('only an entry whose url: is on loopback asks for the base config', () => {
  assert.equal(needsBaseConfig('name: a\nurl: http://localhost:8080/c.yaml'), true)
  assert.equal(needsBaseConfig('name: a\nurl: github:mudler/LocalAI/gallery/chatml.yaml@master'), false)
  assert.equal(needsBaseConfig(''), false)
})
