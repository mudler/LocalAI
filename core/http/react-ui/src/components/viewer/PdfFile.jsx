/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import PdfPages from '../../addons/PdfPages'
import { MAX_PDF } from '../../addons/artifactViewerModel'
import { filesApi } from '../../utils/api'
import LoadError from '../ui/LoadError'
import './viewer.css'

// The bytes of a PDF: of a file of the person's (path), of one not sent yet
// (blob), or already read (data). The bytes stay bytes, so the file gets no
// address a browser could open as a document.
function usePdfBytes({ path, blob, data }) {
  const [state, setState] = useState({ data: data || null, problem: '' })
  const [tick, setTick] = useState(0)
  useEffect(() => {
    if (data) { setState({ data, problem: '' }); return undefined }
    const controller = new AbortController()
    setState({ data: null, problem: '' })
    const read = async () => {
      let source = blob
      if (!source) {
        const r = await fetch(filesApi.contentUrl(path), { credentials: 'same-origin', signal: controller.signal })
        if (r.status === 404) return { problem: 'gone' }
        if (!r.ok) throw new Error(`status ${r.status}`)
        if (Number(r.headers.get('content-length')) > MAX_PDF) { r.body?.cancel(); return { problem: 'large' } }
        source = await r.blob()
      }
      if (source.size > MAX_PDF) return { problem: 'large' }
      return { data: new Uint8Array(await source.arrayBuffer()) }
    }
    read()
      .then((out) => { if (!controller.signal.aborted) setState({ data: null, problem: '', ...out }) })
      .catch(() => { if (!controller.signal.aborted) setState({ data: null, problem: 'failed' }) })
    return () => controller.abort()
  }, [path, blob, data, tick])
  return { ...state, fail: (problem) => setState({ data: null, problem }), retry: () => setTick(n => n + 1) }
}

export default function PdfFile({ path, blob, data, name, zoom = 1 }) {
  const { t } = useTranslation('common')
  const pdf = usePdfBytes({ path, blob, data })
  if (pdf.problem === 'failed') {
    return <LoadError title={t('viewer.failed', { name })} onRetry={pdf.retry} testId="viewer-error" />
  }
  if (pdf.problem) return <p className="fv-note" role="alert" data-testid="viewer-problem">{t(`viewer.pdf.${pdf.problem}`)}</p>
  if (!pdf.data) return <p className="fv-note" role="status">{t('viewer.loading', { name })}</p>
  return <PdfPages data={pdf.data} name={name} zoom={zoom} onError={pdf.fail} />
}
