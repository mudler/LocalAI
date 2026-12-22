import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  MAX_ZOOM, attachmentItem, clampPan, conversationItems, fileItem, imageItem, isMediaName, localItem,
  stepIndex, swipeStep, viewerKind, viewerList, zoomAt, FITTED,
} from '../../src/utils/viewerModel.js'
import { openViewer, setViewerCollection, subscribeViewer } from '../../src/utils/viewerBus.js'

test('viewer: the kind follows the name, then the type', () => {
  assert.equal(viewerKind('a.PNG'), 'image')
  assert.equal(viewerKind('a.svg'), 'image')
  assert.equal(viewerKind('a.pdf'), 'pdf')
  assert.equal(viewerKind('a.mp3'), 'audio')
  assert.equal(viewerKind('a.webm'), 'video')
  assert.equal(viewerKind('blob', 'image/webp'), 'image')
  assert.equal(viewerKind('a.csv'), 'doc')
  assert.equal(viewerKind('a.zip'), 'doc')
  assert.ok(isMediaName('scan.pdf'))
  assert.ok(!isMediaName('report.docx'))
})

test('viewer: items of files, of files not sent and of answer images', () => {
  assert.deepEqual(fileItem({ path: '/Chats/x/a.png', size: 3 }), { key: '/Chats/x/a.png', path: '/Chats/x/a.png', name: 'a.png', size: 3, mime: '', kind: 'image' })
  const staged = localItem({ name: 'a.pdf', size: 2, type: 'application/pdf', base64: 'eA==' }, 1)
  assert.equal(staged.key, 'local:1:a.pdf')
  assert.equal(staged.src, 'data:application/pdf;base64,eA==')
  assert.equal(staged.kind, 'pdf')
  assert.equal(attachmentItem({ path: '', name: 'a.jpg', url: 'blob:x' }).src, 'blob:x')
  assert.equal(attachmentItem({ path: '/a.jpg', name: 'a.jpg' }).path, '/a.jpg')
  assert.equal(imageItem('https://example.com/x/cat%20one.png?s=1').name, 'cat one.png')
  assert.equal(imageItem('data:image/png;base64,AA', '').name, 'image')
})

test('viewer: the files of a chat in the order of the conversation', () => {
  const list = conversationItems([
    { path: '/b.png', name: 'b.png', turn: 2, origin: 'assistant', at: '2' },
    { path: '/a.pdf', name: 'a.pdf', turn: 1, origin: 'user', at: '1' },
    { path: '/s.py', name: 's.py', turn: 1, origin: 'assistant', kind: 'working' },
    { path: '/u.png', name: 'u.png', turn: 2, origin: 'user', at: '3' },
    { path: '/c.md', name: 'c.md', turn: 1, origin: 'assistant', at: '1' },
  ])
  assert.deepEqual(list.map(i => i.path), ['/a.pdf', '/c.md', '/u.png', '/b.png'])
})

test('viewer: previous and next go round, over the collection when it holds the file', () => {
  const all = [fileItem({ path: '/a.png' }), fileItem({ path: '/b.png' })]
  const own = [fileItem({ path: '/x.png' }), fileItem({ path: '/y.png' })]
  assert.deepEqual(viewerList(all[1], [all[1]], all), { items: all, index: 1 })
  assert.deepEqual(viewerList(own[1], own, all), { items: own, index: 1 })
  assert.deepEqual(viewerList(own[0], undefined, undefined), { items: [own[0]], index: 0 })
  assert.equal(stepIndex(0, -1, 3), 2)
  assert.equal(stepIndex(2, 1, 3), 0)

  const seen = []
  const off = subscribeViewer(x => seen.push(x))
  const drop = setViewerCollection(() => all)
  openViewer(all[0])
  drop()
  openViewer(all[0])
  off()
  openViewer(all[0])
  assert.deepEqual(seen.map(x => x.items.length), [2, 1])
})

test('viewer: zoom stays in bounds and keeps the picture over the stage', () => {
  const size = { stageW: 400, stageH: 300, w: 400, h: 300 }
  assert.deepEqual(zoomAt(FITTED, 0.5, 0, 0, size), { scale: 1, x: 0, y: 0 })
  assert.equal(zoomAt(FITTED, 100, 0, 0, size).scale, MAX_ZOOM)
  // The point under the pointer does not move: (100 - x) / scale stays 100.
  assert.deepEqual(zoomAt(FITTED, 2, 100, 0, size), { scale: 2, x: -100, y: 0 })
  assert.deepEqual(clampPan({ scale: 2, x: 999, y: -999 }, size), { scale: 2, x: 200, y: -150 })
  assert.equal(swipeStep(-80, 10), 1)
  assert.equal(swipeStep(80, 10), -1)
  assert.equal(swipeStep(30, 0), 0)
  assert.equal(swipeStep(80, 90), 0)
})
