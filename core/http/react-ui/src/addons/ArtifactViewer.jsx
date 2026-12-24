import { Suspense, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { addonsApi } from '../utils/addonsClient'
import { apiUrl } from '../utils/basePath'
import { AuthContext } from '../context/authState'
import Button from '../components/ui/Button'
import ArtifactCard from './ArtifactCard'
import { artifactDownloadPath, artifactFacts, artifactStatusPath, validArtifactId } from './artifactFacts'
import { AUTO_VIDEO, MAX_PDF, MAX_TEXT, leftMessage, mockDocument } from './artifactViewerModel'
import PdfPages from './PdfPages'
import { viewerKind } from '../utils/viewerModel'
import { lazyWithReload } from '../utils/chunkReload'
import './artifactViewer.css'

// The large viewer, drawn here and not by the app's one host: it goes when this
// file is withdrawn, refused or expired, with the bytes it shows.
const FileViewer = lazyWithReload(() => import('../components/viewer/FileViewer'))

const REFUSED = new Set([401, 403, 404, 410])
const BUSY_RETRIES = 3
const STATUS_RETRIES = 5

const wait = (ms, signal) => new Promise((resolve, reject) => {
  const timer = setTimeout(resolve, ms)
  signal.addEventListener('abort', () => { clearTimeout(timer); reject(signal.reason) }, { once: true })
})

// The bytes of a file, from the host route of its identifier and nowhere else.
// A 503 is the bound of transfers at once, so it is asked again.
async function fetchFile(id, signal) {
  for (let i = 0; ; i++) {
    const r = await fetch(apiUrl(artifactDownloadPath(id)), { credentials: 'same-origin', signal })
    if (r.status !== 503 || i >= BUSY_RETRIES) return r
    await wait(1000 * (i + 1), signal)
  }
}

async function readUpTo(response, limit, onProgress) {
  const reader = response.body.getReader()
  const parts = []
  let size = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) return { parts, truncated: false }
    if (size + value.length > limit) {
      parts.push(value.subarray(0, limit - size))
      reader.cancel().catch(() => {})
      return { parts, truncated: true }
    }
    parts.push(value)
    size += value.length
    onProgress(size)
  }
}

// Draws one private file result in place. The add-on gives an identifier and
// may listen for onGone; name, size, view and bytes all come from the host.
export default function ArtifactViewer({ artifactId, onGone }) {
  const auth = useContext(AuthContext)
  const principal = auth && auth.user ? String(auth.user.id || auth.user.email || '') : ''
  const featureOn = !auth || !auth.authEnabled || (typeof auth.hasFeature === 'function' && auth.hasFeature('addons'))
  const signedOut = !!auth && !auth.loading && !!auth.authEnabled && !auth.user
  const withheld = signedOut || !featureOn
  // Another file or another person starts from nothing.
  return <Viewer key={`${artifactId} ${principal} ${withheld}`} artifactId={artifactId} withheld={withheld} onGone={onGone} />
}

// Asks for the record until the transfer ended, then picks the view.
function Viewer({ artifactId, withheld, onGone }) {
  const { t } = useTranslation('addons')
  const [record, setRecord] = useState(null)
  const [phase, setPhase] = useState(() => (withheld ? 'withdrawn' : validArtifactId(artifactId) ? 'loading' : 'unavailable'))
  const listener = useRef(onGone)
  const told = useRef(false)
  useEffect(() => { listener.current = onGone })

  const gone = () => {
    setRecord(null)
    setPhase('unavailable')
    if (told.current) return
    told.current = true
    if (typeof listener.current === 'function') listener.current()
  }
  const goneRef = useRef(gone)
  useEffect(() => { goneRef.current = gone })

  useEffect(() => {
    if (withheld || !validArtifactId(artifactId)) return undefined
    const controller = new AbortController()
    const { signal } = controller
    const run = async () => {
      let errors = 0
      for (let polls = 0; ; polls++) {
        try {
          const r = await addonsApi.call(artifactStatusPath(artifactId), { signal })
          if (signal.aborted) return
          if (!r || r.id !== artifactId) { setPhase('unavailable'); return }
          errors = 0
          const facts = artifactFacts(r)
          if (facts.expired) { goneRef.current(); return }
          // The card says by itself how a transfer of another kind goes.
          if (facts.state === 'complete' || facts.view.kind === 'none') { setRecord(facts); setPhase('ready'); return }
          if (facts.state !== 'transferring') { setPhase('failed'); return }
        } catch (e) {
          if (signal.aborted) return
          if (e?.status === 401) { setPhase('withdrawn'); return }
          if (REFUSED.has(e?.status)) { goneRef.current(); return }
          if (++errors > STATUS_RETRIES) { setPhase('unavailable'); return }
        }
        await wait(polls < 20 ? 500 : 2000, signal)
      }
    }
    run().catch(() => { /* aborted */ })
    return () => controller.abort()
  }, [artifactId, withheld])

  // A file can run out while it is on the screen. A timer cannot wait longer
  // than 2^31 ms, so a far expiry is taken in steps.
  const expiresAt = record?.expiresAt
  useEffect(() => {
    if (!expiresAt) return undefined
    let timer
    const check = () => {
      const left = expiresAt - Date.now()
      if (left <= 0) goneRef.current()
      else timer = setTimeout(check, Math.min(left, 2 ** 30))
    }
    check()
    return () => clearTimeout(timer)
  }, [expiresAt])

  const view = record ? record.view : null
  return (
    <div className="ao-viewer" data-testid="artifact-viewer" data-kind={view?.kind || ''} data-state={phase}>
      {phase === 'loading' && <p className="ao-viewer__note" role="status">{t('artifact.loading')}</p>}
      {phase === 'withdrawn' && <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-withdrawn">{t('artifact.withdrawn')}</p>}
      {phase === 'unavailable' && <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-unavailable">{t('artifact.unavailable')}</p>}
      {phase === 'failed' && <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-failed">{t('artifact.failed')}</p>}
      {view?.kind === 'none' && <ArtifactCard artifactId={record.id} />}
      {view && view.kind !== 'none' && <FileView record={record} view={view} onGone={gone} />}
    </div>
  )
}

function FileView({ record, view, onGone }) {
  const { t } = useTranslation('addons')
  const { kind, type } = view
  const large = kind === 'video' && !(record.size <= AUTO_VIDEO)
  const [wanted, setWanted] = useState(!large)
  const [attempt, setAttempt] = useState(0)
  const [shown, setShown] = useState(null)
  const [got, setGot] = useState(0)
  const [problem, setProblem] = useState('')
  const [saving, setSaving] = useState('idle')
  const [expanded, setExpanded] = useState(false)
  const lifetime = useRef(null)

  useEffect(() => {
    const controller = new AbortController()
    lifetime.current = controller
    return () => controller.abort()
  }, [])

  // A refusal forgets what was loaded: the person may no longer read it. The
  // route refuses a removed file like a forbidden one, so the record is asked
  // for again to tell the two apart.
  const refused = async () => {
    setWanted(false)
    setShown(null)
    setProblem('denied')
    const { signal } = lifetime.current
    try {
      const r = await addonsApi.call(artifactStatusPath(record.id), { signal })
      if (!signal.aborted && r?.id === record.id && artifactFacts(r).expired) onGone()
    } catch (e) {
      if (!signal.aborted && e?.status !== 401 && REFUSED.has(e?.status)) onGone()
    }
  }
  const refusedRef = useRef(refused)
  useEffect(() => { refusedRef.current = refused })

  useEffect(() => {
    if (!wanted) return undefined
    const controller = new AbortController()
    const { signal } = controller
    let url = ''
    setProblem('')
    setGot(0)
    const load = async () => {
      const r = await fetchFile(record.id, signal)
      if (REFUSED.has(r.status)) { refusedRef.current(); return }
      if (!r.ok) throw new Error(`status ${r.status}`)
      const limit = kind === 'text' ? MAX_TEXT : kind === 'pdf' ? MAX_PDF : Infinity
      const { parts, truncated } = await readUpTo(r, limit, (n) => { if (kind === 'video') setGot(n) })
      if (kind === 'image' || kind === 'video') {
        if (signal.aborted) return
        // The type is the table's: the route serves some of these as plain bytes.
        url = URL.createObjectURL(new Blob(parts, { type }))
        setShown({ url })
        return
      }
      // The record gave no size, or a wrong one: half a PDF is no PDF.
      if (kind === 'pdf' && truncated) { setProblem('broken'); return }
      const bytes = await new Blob(parts).arrayBuffer()
      if (signal.aborted) return
      // The bytes stay bytes: a PDF gets no address a browser could open.
      if (kind === 'pdf') { setShown({ data: new Uint8Array(bytes) }); return }
      // `stream` leaves out a character the cut went through.
      const text = new TextDecoder().decode(bytes, { stream: truncated })
      if (kind === 'text') { setShown({ text, truncated }); return }
      const token = Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16)).join('')
      const srcDoc = mockDocument(text, token)
      if (srcDoc === null) setProblem('broken')
      else setShown({ srcDoc, token })
    }
    load().catch(() => { if (!signal.aborted) setProblem('failed') })
    return () => {
      controller.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [record.id, kind, type, wanted, attempt])

  const save = async () => {
    const { signal } = lifetime.current
    setSaving('busy')
    try {
      const r = await fetchFile(record.id, signal)
      if (REFUSED.has(r.status)) { setSaving('idle'); refused(); return }
      if (!r.ok) throw new Error(`status ${r.status}`)
      // Plain bytes, so the address of this copy never renders as a document.
      const blob = new Blob([await r.arrayBuffer()], { type: 'application/octet-stream' })
      if (signal.aborted) return
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = record.name || 'download'
      a.rel = 'noopener'
      document.body.appendChild(a)
      a.click()
      a.remove()
      setTimeout(() => URL.revokeObjectURL(url), 10_000)
      setSaving('idle')
    } catch {
      if (!signal.aborted) setSaving('failed')
    }
  }

  if (problem === 'denied') {
    return <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-denied">{t('artifact.downloadDenied')}</p>
  }

  const percent = record.size ? Math.min(100, Math.floor((got / record.size) * 100)) : 0
  return (
    <>
      {large && !wanted && (
        <div className="ao-viewer__center">
          <Button icon="play" data-testid="artifact-viewer-play" onClick={() => setWanted(true)}>{t('artifactViewer.play')}</Button>
        </div>
      )}
      {wanted && !shown && !problem && (
        <div className="ao-viewer__note" role="status" data-testid="artifact-viewer-loading">
          {large ? (
            <>
              <span>{t('artifactViewer.progress', { percent })}</span>
              <progress className="ao-viewer__progress" max="100" value={percent} />
            </>
          ) : t('artifact.loading')}
        </div>
      )}
      {problem === 'failed' && (
        <div className="ao-viewer__note" role="alert" data-testid="artifact-viewer-error">
          <span>{t('artifact.downloadFailed')}</span>
          <Button size="sm" onClick={() => { setProblem(''); setAttempt(n => n + 1) }}>{t('artifactViewer.retry')}</Button>
        </div>
      )}
      {problem === 'broken' && <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-broken">{t('artifactViewer.broken')}</p>}
      {problem === 'left' && <p className="ao-viewer__note" role="alert" data-testid="artifact-viewer-left">{t('artifactViewer.left')}</p>}
      {shown && ['image', 'pdf', 'text'].includes(kind) && (
        <div className="ao-viewer__tools">
          <Button variant="ghost" size="sm" icon="maximize" data-testid="artifact-viewer-expand" onClick={() => setExpanded(true)}>{t('artifactViewer.expand')}</Button>
        </div>
      )}
      {expanded && shown && (
        <Suspense fallback={null}>
          <FileViewer
            items={[{ key: record.id, name: record.name, size: record.size || 0, mime: type, kind: kind === 'text' ? 'doc' : viewerKind(record.name, type), src: shown.url, data: shown.data, code: shown.text }]}
            index={0} onClose={() => setExpanded(false)} onDownload={save}
          />
        </Suspense>
      )}
      {kind === 'image' && shown && (
        <img className="ao-viewer__image" src={shown.url} alt={record.name} data-testid="artifact-viewer-image" onError={() => setProblem('broken')} />
      )}
      {kind === 'video' && shown && (
        <video className="ao-viewer__video" src={shown.url} controls playsInline preload="metadata" autoPlay={large}
          aria-label={record.name} data-testid="artifact-viewer-video" onError={() => setProblem('broken')} />
      )}
      {kind === 'text' && shown && (
        <>
          <pre className="ao-viewer__text" tabIndex={0} data-testid="artifact-viewer-text">{shown.text}</pre>
          {shown.truncated && <p className="ao-viewer__note" data-testid="artifact-viewer-truncated">{t('artifactViewer.truncated')}</p>}
        </>
      )}
      {kind === 'pdf' && shown && (
        <PdfPages data={shown.data} name={record.name} onError={(why) => { setShown(null); setProblem(why) }} />
      )}
      {kind === 'page' && shown && (
        <MockFrame key={shown.token} srcDoc={shown.srcDoc} token={shown.token} title={t('artifactViewer.frameTitle', { name: record.name })}
          onLeft={() => { setShown(null); setProblem('left') }} />
      )}
      <div className="ao-viewer__foot" data-testid="artifact-viewer-footer">
        <span>{t('artifactViewer.private')}</span>
        {/* A saved HTML file opens with network access, so a page has none. */}
        {!record.page && (
          <Button variant="ghost" size="sm" icon="download" className="ao-viewer__download" busy={saving === 'busy'} data-testid="artifact-viewer-download" onClick={save}>
            {t('artifact.download')}
          </Button>
        )}
      </div>
      {saving === 'failed' && <p className="ao-viewer__note" role="alert">{t('artifact.downloadFailed')}</p>}
    </>
  )
}

// The locked frame of an HTML file. Scripts and nothing else: with
// allow-same-origin beside them the mock could read this page and its session.
// A mock that goes somewhere else, said by its own host script or by a second
// load, is dropped. A mock can silence the first, so neither is a barrier: the
// sandbox and the policy are.
function MockFrame({ srcDoc, token, title, onLeft }) {
  const loads = useRef(0)
  const left = useRef(onLeft)
  useEffect(() => { left.current = onLeft })
  useLayoutEffect(() => {
    const hear = (e) => { if (e.data === leftMessage(token)) left.current() }
    window.addEventListener('message', hear)
    return () => window.removeEventListener('message', hear)
  }, [token])
  return (
    <iframe
      className="ao-viewer__frame" sandbox="allow-scripts" referrerPolicy="no-referrer" srcDoc={srcDoc} title={title}
      data-testid="artifact-viewer-frame"
      onLoad={() => { if (++loads.current > 1) onLeft() }}
    />
  )
}
