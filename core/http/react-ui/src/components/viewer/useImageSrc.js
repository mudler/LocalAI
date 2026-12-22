import { useEffect, useState } from 'react'
import useObjectUrl from '../../hooks/useObjectUrl'
import { filesApi } from '../../utils/api'
import { svgDataUrl } from '../../utils/localUrl'

const isSvg = (item) => item.mime === 'image/svg+xml' || /\.svg$/i.test(item.name || '')

// The data: address of an SVG item. The server hands out SVG as plain bytes,
// which an image does not decode, so it is read here. It becomes a data:
// address and never a blob: one: opened on its own, a blob: document of this
// origin would run the script of the file.
export async function readSvg(item) {
  const text = await (item.blob ? item.blob.text() : filesApi.readText(item.path, 8 << 20))
  return svgDataUrl(text)
}

// The address an <img> draws an image item from.
export default function useImageSrc(item) {
  const svg = isSvg(item) && !item.src
  const [text, setText] = useState({ key: '', src: '' })
  const local = useObjectUrl(!svg && item.blob ? item.blob : null)
  useEffect(() => {
    if (!svg) return undefined
    let current = true
    readSvg(item)
      .then((src) => { if (current) setText({ key: item.key, src }) })
      .catch(() => { if (current) setText({ key: item.key, src: 'data:,' }) })
    return () => { current = false }
  }, [svg, item.key, item.blob, item.path])
  if (item.src) return item.src
  if (svg) return text.key === item.key ? text.src : ''
  if (item.blob) return local || ''
  return item.path ? filesApi.contentUrl(item.path, true) : ''
}
