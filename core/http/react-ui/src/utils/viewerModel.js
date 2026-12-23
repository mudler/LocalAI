// What the file viewer shows, apart from React so node can test it: the item
// of a file, the order of a conversation's files, and the arithmetic of zoom
// and pan. No DOM here.
import { viewOf } from './previewPane.js'

// How the viewer draws a file. 'doc' is every other file: the preview of the
// files pane draws it, or says there is none.
export function viewerKind(name, mime = '') {
  const view = viewOf(name, mime)
  return view === 'image' || view === 'pdf' || view === 'audio' || view === 'video' ? view : 'doc'
}

// The kinds whose chip opens the large viewer and not the files pane.
export const isMediaName = (name, mime = '') => viewerKind(name, mime) !== 'doc'

// A file of the user's files: { path, name, size, mime }.
export function fileItem(f) {
  const name = f.name || String(f.path).split('/').pop()
  return { key: f.path, path: f.path, name, size: f.size || 0, mime: f.mime || '', kind: viewerKind(name, f.mime || '') }
}

// A file the browser holds and has not sent: a File, or one kept as base64.
export function localItem(file, index) {
  const mime = file.type || ''
  return {
    key: `local:${index}:${file.name}`,
    name: file.name,
    size: file.size || 0,
    mime,
    kind: viewerKind(file.name, mime),
    blob: typeof Blob !== 'undefined' && file instanceof Blob ? file : null,
    src: file.base64 ? `data:${mime};base64,${file.base64}` : '',
  }
}

// An image of an answer that is not a file of the chat: a data: or https:
// address the message holds.
export function imageItem(src, alt) {
  const named = /^data:/i.test(src) ? '' : src.replace(/[?#].*$/, '').split('/').pop()
  let name = alt || ''
  if (!name && named) { try { name = decodeURIComponent(named) } catch { name = named } }
  return { key: src, name: name || 'image', size: 0, mime: '', kind: 'image', src }
}

// The item of a file of a message. A message just sent holds no path yet, only
// the address of the browser's copy (url).
export function attachmentItem(a, index = 0) {
  if (a.path) return fileItem(a)
  return { key: a.url || `pending:${index}:${a.name}`, name: a.name, size: a.size || 0, mime: a.mime || '', kind: viewerKind(a.name, a.mime || ''), src: a.url || '' }
}

// The files of a chat in the order of the conversation, for previous and next.
// Working files (scripts and logs made on the way) are left out.
export function conversationItems(files) {
  return (files || [])
    .filter(f => !(f.kind === 'working' && f.origin !== 'user'))
    .map((f, i) => ({ f, i }))
    .sort((a, b) => (a.f.turn || 0) - (b.f.turn || 0)
      || (a.f.origin === 'user' ? 0 : 1) - (b.f.origin === 'user' ? 0 : 1)
      || String(a.f.at || '').localeCompare(String(b.f.at || ''))
      || a.i - b.i)
    .map(({ f }) => fileItem(f))
}

// The list the viewer steps through, and where item is in it: the whole
// collection when it holds the item, else the list the opener gave.
export function viewerList(item, given, collection) {
  for (const list of [collection, given]) {
    const index = (list || []).findIndex(x => x.key === item.key)
    if (index >= 0) return { items: list, index }
  }
  return { items: [item], index: 0 }
}

export const stepIndex = (index, delta, count) => (count > 0 ? ((index + delta) % count + count) % count : 0)

export const MIN_ZOOM = 1
export const MAX_ZOOM = 8
export const ZOOM_STEP = 1.5
export const FITTED = Object.freeze({ scale: 1, x: 0, y: 0 })

export const clampZoom = (scale) => Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, scale))

// Keeps a zoomed picture over the stage: it moves only as far as it sticks out.
// size is { stageW, stageH, w, h }, w and h the picture as fitted.
export function clampPan(view, size) {
  const limit = (picture, stage) => Math.max(0, (picture * view.scale - stage) / 2)
  const mx = limit(size.w, size.stageW)
  const my = limit(size.h, size.stageH)
  return { scale: view.scale, x: Math.min(mx, Math.max(-mx, view.x)) || 0, y: Math.min(my, Math.max(-my, view.y)) || 0 }
}

// Zooms by factor, keeping the point (px, py), measured from the centre of the
// stage, under the pointer.
export function zoomAt(view, factor, px, py, size) {
  const scale = clampZoom(view.scale * factor)
  const k = scale / view.scale
  return clampPan({ scale, x: px - (px - view.x) * k, y: py - (py - view.y) * k }, size)
}

// Which way a swipe on a fitted picture goes: 1 next, -1 previous, 0 neither.
export function swipeStep(dx, dy) {
  if (Math.abs(dx) < 60 || Math.abs(dx) < Math.abs(dy) * 1.5) return 0
  return dx < 0 ? 1 : -1
}
