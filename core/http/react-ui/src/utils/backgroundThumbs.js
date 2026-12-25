// Poster frames of videos for the background picker, drawn in the browser: a
// muted <video> loads the metadata, seeks a little way in, and the frame is
// copied to a small canvas. The result (a blob address and the duration) is
// kept in memory for the page's life, keyed by the file address and its
// change time, so a tile that scrolls away and back costs nothing. At most
// three videos load at once, and a job whose tile left the view before it
// started is dropped.
import { createLimiter } from './backgroundPicker.js'

const WIDTH = 320
const HEIGHT = 200
const limiter = createLimiter(3)
const cache = new Map()
const stats = { started: 0, done: 0, failed: 0, hits: 0 }

export const posterStats = () => ({ ...stats, cached: cache.size })
export const posterCached = (key) => { const hit = cache.get(key); return hit instanceof Promise ? undefined : hit }

function drawPoster(src, signal) {
  return new Promise((resolve, reject) => {
    const video = document.createElement('video')
    let settled = false
    const finish = (fn, value) => {
      if (settled) return
      settled = true
      video.removeAttribute('src')
      video.load()
      fn(value)
    }
    signal?.addEventListener('abort', () => finish(reject, new Error('aborted')))
    video.muted = true
    video.preload = 'metadata'
    video.playsInline = true
    video.onerror = () => finish(reject, new Error('video'))
    video.onloadedmetadata = () => {
      const duration = Number.isFinite(video.duration) ? video.duration : 0
      video.onseeked = () => {
        try {
          const canvas = document.createElement('canvas')
          canvas.width = WIDTH
          canvas.height = HEIGHT
          const ctx = canvas.getContext('2d')
          // Fill the tile like object-fit: cover does.
          const vw = video.videoWidth || WIDTH
          const vh = video.videoHeight || HEIGHT
          const scale = Math.max(WIDTH / vw, HEIGHT / vh)
          const w = vw * scale
          const h = vh * scale
          ctx.drawImage(video, (WIDTH - w) / 2, (HEIGHT - h) / 2, w, h)
          canvas.toBlob((blob) => {
            if (!blob) finish(reject, new Error('canvas'))
            else finish(resolve, { url: URL.createObjectURL(blob), duration })
          }, 'image/jpeg', 0.7)
        } catch (e) { finish(reject, e) }
      }
      // A frame a little in avoids the black first frame; a short clip uses its middle.
      video.currentTime = duration > 0 ? Math.min(1, duration / 2) : 0
    }
    video.src = src
  })
}

// videoPoster returns { url, duration } for a video, from the cache or after
// drawing it. `key` names the cache entry; `signal` drops a job that has not
// started when it aborts. It rejects when the video cannot be read.
export function videoPoster(key, src, signal) {
  const hit = cache.get(key)
  if (hit) {
    stats.hits++
    return hit instanceof Promise ? hit : Promise.resolve(hit)
  }
  const job = limiter.run(() => {
    if (signal?.aborted) throw new Error('aborted')
    stats.started++
    return drawPoster(src, signal)
  }).then((poster) => { stats.done++; cache.set(key, poster); return poster },
    (e) => { stats.failed++; cache.delete(key); throw e })
  cache.set(key, job)
  return job
}

// The duration of a video the picker did not draw (the one the card names).
export function videoDuration(src) {
  return new Promise((resolve) => {
    const video = document.createElement('video')
    const done = (v) => { video.removeAttribute('src'); video.load(); resolve(v) }
    video.preload = 'metadata'
    video.muted = true
    video.onloadedmetadata = () => done(Number.isFinite(video.duration) ? video.duration : 0)
    video.onerror = () => done(0)
    video.src = src
  })
}
