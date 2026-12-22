// Addresses of files the browser holds. A blob: address is a document of this
// origin: opened on its own (a new tab), an SVG or HTML file behind one runs
// its scripts with the session of the person. Such a file never gets a blob:
// address with its own type. A data: document has an opaque origin, so SVG is
// drawn from one.

// The types a browser renders as a document that can run script.
const ACTIVE_TYPE = /^\s*(text\/html|text\/xml|application\/xml|[^;]*\+xml)\s*(;|$)/i

// The blob itself, or the same bytes as plain bytes when a browser would run
// them.
export function inertBlob(blob) {
  return ACTIVE_TYPE.test(blob.type || '') ? new Blob([blob], { type: 'application/octet-stream' }) : blob
}

export const svgDataUrl = (text) => `data:image/svg+xml;charset=utf-8,${encodeURIComponent(text)}`

// The address an <img> draws a local image file from: data: for SVG, blob:
// for the raster types.
export async function localImageUrl(file) {
  if (/^image\/svg\+xml/i.test(file.type)) return svgDataUrl(await file.text())
  return URL.createObjectURL(inertBlob(file))
}
