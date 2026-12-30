/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from '../components/Icon'
import PageFrame from '../components/PageFrame'
import PageLinkAsk from '../components/PageLinkAsk'
import { usePageLinks } from '../hooks/usePageLinks'
import TrustSheet, { SourceSheet } from '../components/pages/TrustSheet'
import PageAiConsent from '../components/pages/PageAiConsent'
import { usePageAi } from '../hooks/usePageAi'
import { sharedPageKey } from '../utils/pageAiConsent'
import { useTheme } from '../contexts/ThemeContext'
import { chatsApi, sharedPagesApi } from '../utils/api'
import { CAP_CHAT } from '../utils/capabilities'
import { readLastModel } from '../utils/lastModel'
import { authorOf, isPageName } from '../utils/pages'
import { folderLabel, refreshSharedPages } from '../hooks/useSharedPages'
import { SendAsk } from './PageView'
import './pages.css'
import { Button, EmptyState, Tag } from '../components/ui'

const MAX_ASKS = 3
const POLL = 30_000
// The error types that say an administrator turned sharing off.
const OFF_TYPES = new Set(['shared_pages_off', 'sharing_disabled', 'user_page_shares_off'])
let nextAsk = 0

// The pill of the strip for each state of the consent (mockups 12, 13, 14).
const PILL = {
  notYet: { tone: 'warn', icon: 'warning' },
  not: { tone: 'warn', icon: 'warning' },
  changed: { tone: 'warn', icon: 'warning' },
  once: { tone: 'ok', icon: 'check-circle' },
  allowed: { tone: 'ok', icon: 'check-circle' },
}

// /app/pages/shared/:folder/:name: a page of a shared folder. Nothing in it
// runs until the viewer allows its version in the trust sheet: the frame is
// built only with a consent, every call of its bridge names the version that
// runs, and a refused call (the consent was revoked, here or elsewhere, or an
// administrator turned shared pages off) takes the frame down.
export default function SharedPageView() {
  const { folder, name } = useParams()
  const { t } = useTranslation('pages')
  const { theme } = useTheme()
  const [src, setSrc] = useState(null) // the answer of GET, as last read
  const [status, setStatus] = useState('loading') // loading, ready, notfound, off, error
  const [error, setError] = useState('')
  const [run, setRun] = useState(null) // {html, page, hash, token}: the version that runs
  const [sheet, setSheet] = useState(null) // 'first' | 'changed' | null
  const [declined, setDeclined] = useState(false)
  const [stopped, setStopped] = useState('') // why a running page was stopped
  const [source, setSource] = useState(false)
  const [busy, setBusy] = useState(false)
  const [sheetError, setSheetError] = useState('')
  const [newer, setNewer] = useState(null) // a newer version while one runs
  const [menu, setMenu] = useState(false)
  const [frameKey, setFrameKey] = useState(0)
  const [navigated, setNavigated] = useState(false)
  const [asks, setAsks] = useState([])
  const [chats, setChats] = useState([])
  const frameRef = useRef(null)
  const links = usePageLinks()
  const asksRef = useRef(asks)
  asksRef.current = asks
  const runRef = useRef(run)
  runRef.current = run

  const load = useCallback(async ({ quiet = false } = {}) => {
    if (!isPageName(name) || !/^\d+$/.test(folder || '')) {
      setStatus('notfound')
      return null
    }
    try {
      const res = await sharedPagesApi.get(folder, name)
      setSrc(res)
      setStatus('ready')
      return res
    } catch (e) {
      if (quiet) return null
      if (OFF_TYPES.has(e?.body?.error?.type)) setStatus('off')
      else setStatus(e?.status === 404 || e?.status === 400 ? 'notfound' : 'error')
      setError(e?.message || '')
      return null
    }
  }, [folder, name])

  // The first read decides: an allowed version runs at once, anything else
  // opens the sheet and runs nothing.
  useEffect(() => {
    let live = true
    setSrc(null); setRun(null); setSheet(null); setDeclined(false); setStopped(''); setNewer(null); setAsks([])
    load().then((res) => {
      if (!live || !res) return
      if (res.consent?.state === 'allowed') setRun({ html: res.html, page: res.page, hash: res.page.hash, token: '' })
      else setSheet(res.consent?.state === 'changed' ? 'changed' : 'first')
    })
    return () => { live = false }
  }, [load])

  // While a version runs, look for a newer one: it keeps running, and the strip
  // offers to review the change.
  useEffect(() => {
    if (!run) return undefined
    const id = setInterval(async () => {
      if (document.hidden) return
      const res = await load({ quiet: true })
      if (res && runRef.current && res.page.hash !== runRef.current.hash) setNewer(res)
    }, POLL)
    return () => clearInterval(id)
  }, [run, load])

  const allow = async (once) => {
    const target = newer || src
    setBusy(true)
    setSheetError('')
    try {
      const res = await sharedPagesApi.allow(folder, name, target.page.hash, once)
      setRun({ html: target.html, page: target.page, hash: res.hash, token: res.token || '' })
      setSrc(target)
      setNewer(null)
      setSheet(null)
      setDeclined(false)
      setStopped('')
      setNavigated(false)
      setFrameKey((k) => k + 1)
      refreshSharedPages()
    } catch (e) {
      if (e?.status === 409) {
        // The author changed it while the sheet was open: show the new one.
        const fresh = await load({ quiet: true })
        setSheetError(t('trust.changedMeanwhile'))
        if (fresh) setSheet(fresh.consent?.state === 'changed' ? 'changed' : 'first')
      } else {
        setSheetError(e?.message || 'error')
      }
    } finally {
      setBusy(false)
    }
  }

  const cancel = () => {
    setSheet(null)
    setSource(false)
    if (!run) setDeclined(true)
  }

  const revoke = async () => {
    setMenu(false)
    try {
      await sharedPagesApi.revoke(folder, name)
    } catch (e) {
      setError(e?.message || '')
    }
    setRun(null)
    setStopped('revoked')
    setDeclined(true)
    refreshSharedPages()
    load({ quiet: true })
  }

  const onRefused = useCallback((e) => {
    setRun(null)
    setStopped(OFF_TYPES.has(e?.body?.error?.type) ? 'off' : 'refused')
    setDeclined(true)
    load({ quiet: true })
  }, [load])

  const frame = run ? { hash: run.hash, token: run.token } : null
  // A read or write of a page that is no longer shared with you answers 404,
  // like a file that is not there. The host cannot tell them apart from the
  // answer, so it asks for the page itself: when that is gone too, the page
  // lost its grant (a revoke) and the frame stops at this call.
  const watch = useCallback((call) => call.catch(async (e) => {
    if (e?.status === 404) {
      const gone = await sharedPagesApi.get(folder, name).then(() => false, (g) => g?.status === 404)
      if (gone) setTimeout(() => onRefused(e), 0)
    }
    throw e
  }), [folder, name, onRefused])
  const files = useMemo(() => (frame ? {
    read: (path) => watch(sharedPagesApi.read(folder, name, frame, path)),
    readImage: (path) => watch(sharedPagesApi.readImage(folder, name, frame, path)),
    write: (path, content, base) => watch(sharedPagesApi.write(folder, name, frame, path, content, base)),
    list: async (dir) => (await watch(sharedPagesApi.files(folder, name, frame, dir))).entries || [],
  } : null), [folder, name, frame?.hash, frame?.token, watch]) // eslint-disable-line react-hooks/exhaustive-deps

  // The AI of the page: asked after the version was allowed to run, and again
  // when its code changes. Author-mode grants run on the author's account.
  const pageAi = usePageAi({
    pageKey: sharedPageKey(folder, name),
    page: run?.page,
    callPage: (fr, body, signal) => sharedPagesApi.aiCall(folder, name, fr, body, signal),
    getFrame: () => frame,
    // onAiConfirm is defined below; it is called only after this render.
    confirm: (text) => onAiConfirm(text),
  })

  const onPageSend = useCallback((text) => new Promise((resolve, reject) => {
    if (asksRef.current.filter((a) => a.status !== 'sent').length >= MAX_ASKS) {
      reject(new Error('too many messages are waiting'))
      return
    }
    const item = { id: ++nextAsk, text, resolve, status: 'idle' }
    asksRef.current = [...asksRef.current, item]
    setAsks((list) => [...list, item])
    chatsApi.list(20, 'chat').then((res) => setChats(res.conversations || [])).catch(() => {})
  }), [])
  // The chat kind of the page SDK: the same ask, and the message goes to the
  // page's chat only after the person pressed Send.
  const onAiConfirm = useCallback((text) => new Promise((resolve) => {
    if (asksRef.current.filter((a) => a.status !== 'sent').length >= MAX_ASKS) {
      resolve(false)
      return
    }
    const item = { id: ++nextAsk, text, ai: true, resolve: (r) => resolve(Boolean(r?.sent)), status: 'idle' }
    asksRef.current = [...asksRef.current, item]
    setAsks((list) => [...list, item])
  }), [])
  const patchAsk = (id, patch) => setAsks((list) => list.map((a) => (a.id === id ? { ...a, ...patch } : a)))
  const sendAsk = async (a, target) => {
    if (a.ai) {
      a.resolve({ sent: true })
      asksRef.current = asksRef.current.filter((x) => x.id !== a.id)
      setAsks((list) => list.filter((x) => x.id !== a.id))
      return
    }
    patchAsk(a.id, { status: 'sending', error: '' })
    try {
      const res = await sharedPagesApi.send(folder, name, frame, a.text, target, readLastModel(CAP_CHAT))
      a.resolve({ sent: true, chat_id: res.chat_id })
      patchAsk(a.id, { status: 'sent', result: res })
    } catch (e) {
      patchAsk(a.id, { status: 'idle', error: e?.message || 'error' })
      if (e?.status === 403) onRefused(e)
    }
  }
  const dismissAsk = (a) => {
    if (a.status !== 'sent') a.resolve({ sent: false })
    setAsks((list) => list.filter((x) => x.id !== a.id))
  }

  if (status !== 'ready' && status !== 'loading') {
    const key = status === 'off' ? 'shared.off' : status === 'notfound' ? 'shared.gone' : 'view.failed'
    return (
      <div className="page page--medium pg-page" data-testid="page-view">
        <EmptyState
          variant="unavailable"
          title={t(key, { message: error })}
          testId={`shared-${status}`}
          actions={<>
            <Button icon="arrow-left" to="/app/pages">{t('view.back')}</Button>
          </>}
        />
      </div>
    )
  }

  const page = (run?.page) || src?.page
  const author = page ? authorOf(page, t('trust.someone')) : ''
  const folderText = page ? folderLabel(page.folder) : ''
  const userShared = page?.user_shared === true
  // A page that a person shared shows no path: the folder is theirs.
  const inPath = `${folderText}/pages/${name}`
  let pill = 'notYet'
  if (run) pill = run.token ? 'once' : 'allowed'
  else if (src?.consent?.state === 'changed') pill = 'changed'
  else if (declined) pill = 'not'
  const pillText = t(`trust.pill.${pill}`)
  const shownSrc = sheet === 'changed' && newer ? newer : src

  return (
    <div className="pg-view" data-testid="page-view" data-shared="true">
      <header className="pg-strip">
        <span className="icon-chip tone-primary pg-strip__chip"><Icon name="users" /></span>
        <div className="pg-strip__id">
          <h1 className="pg-strip__title">{page?.title || name}</h1>
          {!userShared && <code className="pg-strip__path">{inPath}</code>}
        </div>
        {page && (
          <div className="pg-strip__pills">
            <Tag tone={PILL[pill].tone} icon={PILL[pill].icon} testId="shared-pill" data-state={pill}>
              {pillText}
            </Tag>
            <Tag icon="user" testId="shared-author">{t('trust.from', { author })}</Tag>
            {page.user_shared === true && ['view', 'use', 'edit'].includes(page.role) && (
              <Tag testId="shared-role">{t(`share.role.${page.role}`)}</Tag>
            )}
            {page.user_shared === true && page.role === 'view' && (
              <Tag icon="eye" testId="shared-view-only">{t('share.viewOnly')}</Tag>
            )}
            {run && <Tag icon="user" title={t('view.runsAsYouHint')}>{t('view.runsAsYou')}</Tag>}
          </div>
        )}
        <div className="pg-strip__actions">
          {run && (
            <Button variant="ghost" size="sm" icon="refresh" onClick={() => { setNavigated(false); setFrameKey((k) => k + 1) }} data-testid="page-reload">
              {t('view.reload')}
            </Button>
          )}
          {(run || src?.consent?.state === 'allowed' || src?.consent?.state === 'changed') && (
            <span className="pg-menu">
              <Button variant="ghost" size="sm" icon="more-vertical" aria-haspopup="menu" aria-expanded={menu} aria-label={t('shared.menu')} onClick={() => setMenu((m) => !m)} data-testid="shared-menu" />
              {menu && (
                <span className="pg-menu__list" role="menu">
                  <button type="button" role="menuitem" onClick={revoke} data-testid="shared-revoke"><Icon name="ban" /> {t('viewer.stopAllowing')}</button>
                </span>
              )}
            </span>
          )}
        </div>
      </header>

      {newer && run && (
        <div className="pg-asks">
          <div className="pg-ask" role="status" data-testid="shared-newer">
            <Icon name="info" className="pg-ask__icon" />
            <span className="pg-ask__label">{t('viewer.authorChanged', { author })}</span>
            <span className="pg-ask__actions"><Button size="sm" onClick={() => setSheet('changed')}>{t('shared.review')}</Button></span>
          </div>
        </div>
      )}

      {asks.length > 0 && (
        <div className="pg-asks">
          {asks.map((a) => (
            <SendAsk key={a.id} ask={a} chats={chats} t={t} onSend={(target) => sendAsk(a, target)} onDismiss={() => dismissAsk(a)} />
          ))}
        </div>
      )}

      {links.link && (
        <div className="pg-asks">
          <PageLinkAsk key={links.link.id} link={links.link} t={t} onOpen={links.open} onCancel={links.cancel} />
        </div>
      )}

      <section className="pg-stage" aria-label={t('view.frameTitle', { title: page?.title || name })}>
        <div className="pg-stage__bar">
          <Icon name="lock" /> {run ? (userShared ? t('viewer.sandboxUser') : t('viewer.sandboxShared', { folder: inPath })) : (userShared ? t('trust.user.chrome') : t('trust.frame.chrome', { folder: folderText }))}
        </div>
        {status === 'loading' || !src ? (
          <div className="pg-stage__state" role="status"><Icon name="spinner" spin /> {t('view.loading')}</div>
        ) : run && (pageAi.state === 'ask' || pageAi.state === 'changed') ? (
          <PageAiConsent grants={pageAi.grants} changed={pageAi.state === 'changed'} author={authorOf(run.page, t('trust.someone'))} onAllow={pageAi.allow} onWithout={pageAi.openWithout} />
        ) : run && !navigated ? (
          <PageFrame
            key={frameKey}
            ref={frameRef}
            page={run.page}
            html={run.html}
            theme={theme}
            title={t('view.frameTitle', { title: run.page.title })}
            files={files}
            codeFiles={run.page.code_files || []}
            onSend={onPageSend}
            onNavigated={() => setNavigated(true)}
            onLink={links.onLink}
            onRefused={onRefused}
            ai={pageAi.frameAi}
          />
        ) : run && navigated ? (
          <div className="pg-stage__state" role="alert" data-testid="page-navigated">
            <span>{t('view.navigated')}</span>
            <Button size="sm" onClick={() => { setNavigated(false); setFrameKey((k) => k + 1) }}>{t('view.reload')}</Button>
          </div>
        ) : (
          <div className="pg-blocked" data-testid={declined ? 'shared-blocked' : 'shared-waiting'}>
            <span className="pg-blocked__icon" aria-hidden="true"><Icon name="lock" /></span>
            <h2 className="pg-blocked__title">{declined ? t('trust.blocked.title') : t('trust.waiting.title')}</h2>
            <p className="pg-blocked__body">
              {stopped ? t(`trust.stopped.${stopped}`) : declined ? (userShared ? t('trust.user.blocked', { author }) : t('trust.blocked.body', { author, folder: folderText })) : t('trust.waiting.body')}
            </p>
            {stopped !== 'off' && (
              <div className="pg-blocked__acts">
                <Button variant="primary" size="sm" onClick={() => setSheet(src.consent?.state === 'changed' ? 'changed' : 'first')} data-testid="shared-review">{t('trust.blocked.review')}</Button>
                <Button variant="ghost" size="sm" icon="code" onClick={() => setSource(true)} data-testid="shared-source">{t('trust.viewSource')}</Button>
              </div>
            )}
          </div>
        )}
      </section>

      {sheet && shownSrc && (
        <TrustSheet
          src={shownSrc}
          changed={sheet === 'changed'}
          busy={busy}
          error={sheetError}
          covered={source}
          onCancel={cancel}
          onAllowOnce={() => allow(true)}
          onAllow={() => allow(false)}
          onSource={() => setSource(true)}
        />
      )}
      {source && shownSrc && <SourceSheet src={shownSrc} onClose={() => setSource(false)} />}
    </div>
  )
}
