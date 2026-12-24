// pdf.js as the file viewer uses it. The legacy build runs in browsers that
// lack the newest language features, Safari and older phones among them.
import { GlobalWorkerOptions, getDocument, version } from 'pdfjs-dist/legacy/build/pdf.mjs'
import workerUrl from 'pdfjs-dist/legacy/build/pdf.worker.min.mjs?url'
import { apiUrl } from '../utils/basePath'

GlobalWorkerOptions.workerSrc = workerUrl

// The files pdf.js reads as it needs them: image decoders for scans, and the
// fonts and character maps of a file that does not carry its own. The build
// copies them beside the bundle (see vite.config.js).
const beside = (dir) => new URL(apiUrl(`/assets/pdfjs-${version}/${dir}/`), window.location.href).href

export function openPdf(data) {
  return getDocument({
    data,
    cMapUrl: beside('cmaps'),
    iccUrl: beside('iccs'),
    standardFontDataUrl: beside('standard_fonts'),
    wasmUrl: beside('wasm'),
    // One image of a hostile file cannot take all the memory.
    maxImageSize: 1 << 25,
    // XFA forms are a second document format with its own layout engine.
    enableXfa: false,
  })
}
