// Storage reclaim as the web UI reads it: the checks on what a person types,
// the same rules the server applies (core/services/reclaim/parse.go and
// settings.go, pkg/vrambudget), and the facts the Storage group shows from
// GET /api/storage.
//
// Nothing here draws or talks to the server. A check returns the key of a
// message under admin:storage.errors, or '' when the server would accept the
// value.

import { parseGoDuration } from './settingsSchema.js'
import { formatBytes } from './format.js'

const SIZE_UNITS = [
  ['KIB', 1024], ['MIB', 1024 ** 2], ['GIB', 1024 ** 3], ['TIB', 1024 ** 4],
  ['KB', 1e3], ['MB', 1e6], ['GB', 1e9], ['TB', 1e12], ['B', 1],
]
const NUMBER = /^\+?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?$/i

// The bytes a size means to the server, or null when it would refuse it.
// Empty is 0: no cap.
export function parseSize(text) {
  const s = String(text ?? '').trim()
  if (!s) return 0
  const upper = s.toUpperCase()
  for (const [unit, factor] of SIZE_UNITS) {
    if (!upper.endsWith(unit)) continue
    const raw = upper.slice(0, -unit.length).trim()
    return NUMBER.test(raw) ? Math.floor(Number(raw) * factor) : null
  }
  if (!NUMBER.test(s)) return null
  const n = Number(s)
  // A bare number up to 1 is a fraction to the parser, which is not a size,
  // and a bare number above 1 is a byte count and must be whole.
  if ((n > 0 && n <= 1) || !Number.isInteger(n)) return null
  return n
}

function minFreeError(text) {
  const s = String(text ?? '').trim()
  // "auto" is the low watermark of the disk prompt cache.
  if (s.toLowerCase() === 'auto') return ''
  if (s.endsWith('%')) {
    const raw = s.slice(0, -1).trim()
    return NUMBER.test(raw) && Number(raw) <= 100 ? '' : 'percent'
  }
  return parseSize(s) === null ? 'minFree' : ''
}

const HOUR_MS = 3600000

function ttlError(text) {
  const s = String(text ?? '').trim()
  if (!s || s === '0') return ''
  let ms
  if (s.endsWith('d')) {
    const raw = s.slice(0, -1)
    ms = NUMBER.test(raw) ? Number(raw) * 24 * HOUR_MS : null
  } else {
    ms = parseGoDuration(s)
  }
  if (ms === null || ms < 0) return 'ttl'
  return ms < HOUR_MS ? 'ttlShort' : ''
}

function intervalError(text) {
  const ms = parseGoDuration(text)
  if (ms === null) return 'interval'
  return ms < 10000 ? 'intervalShort' : ''
}

const CHECKS = { size: v => (parseSize(v) === null ? 'size' : ''), minFree: minFreeError, ttl: ttlError, interval: intervalError }

// The key of the error of a storage field's value, or ''.
export function storageFieldError(field, value) {
  return CHECKS[field.check]?.(value) || ''
}

// When a typed size reads differently in the way this UI counts (1 GB is
// 1024 MB here, 1000 MB to the server's "GB"), the pair to show under the
// field: { typed, shown }. Null when there is nothing to explain.
export function sizeConversion(field, value) {
  if (field.check !== 'size' && field.check !== 'minFree') return null
  const typed = String(value ?? '').trim()
  if (!typed || typed.endsWith('%') || typed.toLowerCase() === 'auto') return null
  const bytes = parseSize(typed)
  if (!bytes) return null
  const shown = formatBytes(bytes)
  const plain = typed.toUpperCase().replace(/\s+/g, '').replace('IB', 'B')
  return plain === shown.replace(/\s+/g, '') ? null : { typed, shown }
}

// The setting a 400 of POST /api/settings is about, from the server's
// sentence ("Invalid storage reclaim setting: models ttl ..."). Null when the
// failure is not about storage reclaim.
export function reclaimSaveError(err) {
  const message = String(err?.message || '')
  if (err?.status !== 400 || !message.startsWith('Invalid storage reclaim setting')) return null
  const named = message.match(/(models|outputs|staging) (max_size|min_free|ttl|policy)/)
  const key = named ? `reclaim_${named[1]}_${named[2]}` : message.includes('reclaim_interval') ? 'reclaim_interval' : null
  return { key, message }
}

// The free space a category keeps, in bytes: an amount, or a share of the disk.
export function floorBytes(category) {
  const limits = category?.limits || {}
  // For "auto" the server gives the watermark of the disk in min_free_bytes.
  if (limits.min_free_bytes > 0) return limits.min_free_bytes
  return Math.round(((limits.min_free_percent || 0) / 100) * (category?.disk_total_bytes || 0))
}

export function overLimit(category) {
  if (!category?.enabled) return false
  const max = category.limits?.max_size_bytes || 0
  if (max > 0 && category.used_bytes > max) return true
  return category.disk_total_bytes > 0 && category.disk_free_bytes < floorBytes(category)
}

export function percentOf(part, whole) {
  if (!(whole > 0)) return 0
  return Math.min(100, Math.max(0, (part / whole) * 100))
}

export function bytes(n) {
  return n > 0 ? formatBytes(n) : '0 B'
}

// "7 days", "36 hours", in the person's language.
export function spanText(seconds, lang) {
  const [value, unit] = seconds % 86400 === 0 ? [seconds / 86400, 'day']
    : seconds % 3600 === 0 ? [seconds / 3600, 'hour']
      : [Math.round(seconds / 60), 'minute']
  return new Intl.NumberFormat(lang, { style: 'unit', unit, unitDisplay: 'long' }).format(value)
}

const AGO = [['day', 86400], ['hour', 3600], ['minute', 60]]

// "62 days ago". A time the server never set (year 1) reads as a dash.
export function agoText(iso, lang, now = Date.now()) {
  const at = Date.parse(iso)
  if (!Number.isFinite(at) || at <= 0) return '—'
  const seconds = Math.max(0, (now - at) / 1000)
  const [unit, size] = AGO.find(([, s]) => seconds >= s) || ['minute', 60]
  return new Intl.RelativeTimeFormat(lang, { numeric: 'auto' }).format(-Math.floor(seconds / size), unit)
}
