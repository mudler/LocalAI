/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation, useOutletContext, useSearchParams } from 'react-router-dom'
import { useOAuthConnections } from '../hooks/useOAuthConnections'
import OAuthNotices from '../components/connectors/OAuthNotices'
import './connectors.css'
import ConfirmDialog from '../components/ConfirmDialog'
import ConnectionsTabs from '../components/connectors/ConnectionsTabs'
import { Button, Callout, EmptyState, LoadError, PageHeader, PaneLayout, SearchField, Segmented, PageLoading } from '../components/ui'
import ConnectorRow from '../components/mcp/ConnectorRow'
import ConnectorDetails from '../components/mcp/ConnectorDetails'
import LoopbackSheet from '../components/mcp/LoopbackSheet'
import ConnectorSheet from '../components/mcp/ConnectorSheet'
import { useAuth } from '../context/AuthContext'
import { chatMCPConnectorsApi } from '../utils/api'
import { pluginsApi } from '../utils/pluginsClient'
import { pluginNames } from '../utils/chatPlugins'
import {
  STATE_FILTERS, browserImportBody, checkRecord, connectorState, currentCheck, dropCheck, emptyMCP, filterConnectors,
  forgetBrowserServers, formOf, mcpPayload, mcpTarget, readBrowserServers, readChecks, writeChecks,
} from '../utils/chatMCP'
import '../components/addons/addons.css'
import '../components/mcp/mcp.css'

const storage = () => { try { return window.localStorage } catch { return null } }
const DOCS = 'https://localai.io/docs/features/chats-connectors/mcp-servers/'
// The search and the filter show from this many connectors: below it the list
// fits on one screen and the toolbar is noise.
const TOOLBAR_FROM = 4

function ImportBanner({ servers, busy, onImport, t }) {
  return (
    <Callout
      className="mcp-import"
      title={t('mcpPage.import.title')}
      testId="mcp-import"
      role="note"
      icon="import"
      actions={(
        <Button size="sm" icon="import" busy={busy} onClick={onImport}>
          {busy ? t('mcpPage.import.busy') : servers.length === 1 ? t('mcpPage.import.buttonOne') : t('mcpPage.import.button', { count: servers.length })}
        </Button>
      )}
    >
      {t('mcpPage.import.text')}
      <ul className="mcp-import__list">
        {servers.map((s) => (
          <li key={s.id || s.url}>
            <span className="mcp-import__name">{s.name || mcpTarget({ transport: 'http', url: s.url })}</span>
            <span className="mcp-mono">{mcpTarget({ transport: 'http', url: s.url })}</span>
            {s.headerCount > 0 && <span>{t('mcpPage.import.headersCount', { count: s.headerCount })}</span>}
          </li>
        ))}
      </ul>
    </Callout>
  )
}

// The user's MCP connectors: MCP servers that chats and saved agents can use.
// The list follows the Add-ons page (rows, a state chip each, search and a
// state filter, details beside the list); add and edit are a side sheet that
// saves, then tests, then turns the connector on.
export default function ChatMCPConnectors() {
  const { t } = useTranslation('chats')
  const { isAdmin, hasFeature } = useAuth()
  const { addToast } = useOutletContext() || {}
  const [params, setParams] = useSearchParams()
  const [items, setItems] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [error, setError] = useState('')
  const [forbidden, setForbidden] = useState('')
  const [note, setNote] = useState('')
  const [checks, setChecks] = useState(() => { const s = storage(); return s ? readChecks(s) : {} })
  const [testing, setTesting] = useState({})
  const [busy, setBusy] = useState({})
  const [sheet, setSheet] = useState(null)
  const [toRemove, setToRemove] = useState(null)
  const [removing, setRemoving] = useState(false)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const [testingAll, setTestingAll] = useState(false)
  const [browser, setBrowser] = useState(() => { const s = storage(); return s ? readBrowserServers(s) : [] })
  const [importing, setImporting] = useState(false)
  const alive = useRef(true)
  useEffect(() => () => { alive.current = false }, [])

  const fail = useCallback((e) => {
    if (e?.status === 403) { setForbidden(e.message || t('mcpPage.forbidden')); return }
    setError(e?.message || t('errors.send'))
  }, [t])

  // A failed read replaces the list with an error; it never looks like an
  // empty list. A refresh after an action keeps what is on screen.
  const load = useCallback(async () => {
    try {
      const res = await chatMCPConnectorsApi.list()
      setItems(res.connectors || [])
      setLoadError(null)
      setForbidden('')
    } catch (e) {
      if (e?.status === 403) { fail(e); return }
      setLoadError(e)
    }
  }, [fail])

  useEffect(() => { load() }, [load])

  // The names of the plugins that own connectors, for their read-only rows.
  // Best effort: a row without a name shows the plugin's server name.
  const [plugins, setPlugins] = useState({})
  const hasPluginRows = (items || []).some((c) => c.plugin_install)
  useEffect(() => {
    if (!hasPluginRows || !hasFeature('plugins')) return undefined
    const ctl = new AbortController()
    pluginsApi.installs({}, ctl.signal).then((list) => setPlugins(pluginNames(list))).catch(() => {})
    return () => ctl.abort()
  }, [hasPluginRows, hasFeature])

  // The last test of each connector stays in this browser, so a returning
  // person sees the last known state with its time.
  const remember = useCallback((c, record) => {
    setChecks(prev => {
      const next = { ...prev, [c.id]: record }
      const s = storage()
      if (s) writeChecks(s, next)
      return next
    })
  }, [])

  const test = useCallback(async (c, detectOAuth = false) => {
    setTesting(x => ({ ...x, [c.id]: true }))
    let record
    try {
      const result = await chatMCPConnectorsApi.test(c.id, detectOAuth)
      record = checkRecord(c, result)
      if (detectOAuth && !record.ok && result.oauth_available === true) record.oauthAvailable = true
    } catch (e) {
      if (e?.status === 403) { fail(e); setTesting(x => ({ ...x, [c.id]: false })); return null }
      record = checkRecord(c, { ok: false, error: e?.message || t('errors.send') })
    }
    remember(c, record)
    if (c.oauth && !record.ok) await load()
    setTesting(x => ({ ...x, [c.id]: false }))
    return record
  }, [fail, load, remember, t])

  const location = useLocation()
  const [loopback, setLoopback] = useState(null)
  const oauth = useOAuthConnections({ t, location, setParams, setError, fail, load, onLoopback: setLoopback, api: chatMCPConnectorsApi })
  const checkAfterLogin = useRef(oauth.returned?.outcome === 'ok' ? params.get('detail') : '')
  useEffect(() => {
    const c = items?.find(x => x.id === checkAfterLogin.current)
    if (!c || c.oauth?.state !== 'connected') return
    checkAfterLogin.current = ''
    test(c)
  }, [items, test])

  const testAll = async () => {
    setTestingAll(true)
    for (const c of (items || []).filter(x => x.enabled)) {
      if (!alive.current) return
      await test(c)
    }
    setTestingAll(false)
    addToast?.(t('mcpPage.toolbar.testedAll'), 'info')
  }

  const toggle = async (c, on) => {
    setError('')
    setBusy(x => ({ ...x, [c.id]: true }))
    setItems(list => list.map(x => (x.id === c.id ? { ...x, enabled: on } : x)))
    try {
      const res = on ? await chatMCPConnectorsApi.enable(c.id) : await chatMCPConnectorsApi.disable(c.id)
      if (res && res.id) setItems(list => list.map(x => (x.id === c.id ? { ...x, ...res } : x)))
      addToast?.(on ? t('mcpPage.toasts.on', { name: c.name }) : t('mcpPage.toasts.off', { name: c.name }), 'success')
    } catch (e) {
      setItems(list => list.map(x => (x.id === c.id ? { ...x, enabled: !on } : x)))
      fail(e)
    } finally {
      setBusy(x => ({ ...x, [c.id]: false }))
    }
  }

  const setChatAccess = async (c, useInChats) => {
    setError('')
    setBusy(x => ({ ...x, [c.id]: true }))
    try {
      // PUT replaces the public settings. Omit credentials and OAuth fields
      // to preserve the stored login, and keep command arguments verbatim.
      const { name, transport, url, command, args, enabled } = c
      const updated = await chatMCPConnectorsApi.update(c.id, {
        name, transport, url, command, args, enabled, agents_only: !useInChats,
      })
      setItems(list => list.map(x => x.id === c.id ? updated : x))
    } catch (e) {
      fail(e)
    } finally {
      setBusy(x => ({ ...x, [c.id]: false }))
    }
  }

  const remove = async () => {
    const c = toRemove
    setRemoving(true)
    setError('')
    try {
      await chatMCPConnectorsApi.remove(c.id)
      setToRemove(null)
      if (params.get('detail') === c.id) closeDetail()
      addToast?.(t('mcpPage.toasts.removed', { name: c.name }), 'success')
      await load()
    } catch (e) {
      setToRemove(null)
      fail(e)
    } finally {
      setRemoving(false)
    }
  }

  // The sheet saves and hands back the stored connector; the list follows.
  const save = async (form) => {
    const body = mcpPayload(form)
    const c = form.id ? await chatMCPConnectorsApi.update(form.id, body) : await chatMCPConnectorsApi.create(body)
    setChecks(prev => {
      const next = dropCheck(prev, c.id)
      const s = storage()
      if (s) writeChecks(s, next)
      return next
    })
    setItems(list => {
      const rest = (list || []).filter(x => x.id !== c.id)
      return [...rest, c].sort((a, b) => a.name.localeCompare(b.name))
    })
    // No toast: the sheet stays open and says it saved.
    return c
  }

  const turnOn = async (c) => {
    const res = await chatMCPConnectorsApi.enable(c.id)
    const next = res && res.id ? res : { ...c, enabled: true }
    setItems(list => list.map(x => (x.id === c.id ? next : x)))
    addToast?.(t('mcpPage.toasts.on', { name: c.name }), 'success')
    return next
  }

  const openSheet = (form, focus) => { setError(''); setNote(''); setSheet({ form, focus, key: Date.now() }) }
  const openAdd = () => openSheet(emptyMCP())
  const openEdit = (c) => openSheet(formOf(c))
  const openReauth = (c) => c.oauth ? oauth.connect(c) : openSheet({ ...formOf(c), authMode: 'token' }, 'token')
  const closeSheet = () => { setSheet(null); load() }

  const detailId = params.get('detail') || ''
  const openDetail = (id) => setParams(prev => { const out = new URLSearchParams(prev); out.set('detail', id); return out })
  function closeDetail() {
    const id = detailId
    setParams(prev => { const out = new URLSearchParams(prev); out.delete('detail'); return out }, { replace: true })
    requestAnimationFrame(() => document.querySelector(`[data-testid="mcp-row"][data-id="${CSS.escape(id)}"] .ao-tile__open`)?.focus())
  }

  const importAll = async () => {
    const s = storage()
    if (!s) return
    setImporting(true)
    setError('')
    setNote('')
    const taken = (items || []).map((c) => c.name)
    const done = []
    const problems = []
    for (const server of browser) {
      const body = browserImportBody(server, taken)
      try {
        await chatMCPConnectorsApi.create(body)
        taken.push(body.name)
        done.push(server.id)
      } catch (e) {
        problems.push(t('mcpPage.import.failed', { name: server.name || mcpTarget({ transport: 'http', url: server.url }), error: e?.message || '' }))
      }
    }
    // A token leaves the browser only for a server the API accepted.
    forgetBrowserServers(s, done)
    setBrowser(readBrowserServers(s))
    setNote([done.length ? t('mcpPage.import.done', { count: done.length }) : '', ...problems, problems.length ? t('mcpPage.import.left') : ''].filter(Boolean).join(' '))
    setImporting(false)
    await load()
  }

  const view = useMemo(() => filterConnectors(items || [], { query, filter, checks }), [items, query, filter, checks])
  const loading = items === null && !loadError && !forbidden
  const empty = items !== null && items.length === 0 && !loadError
  const detail = (items || []).find(c => c.id === detailId) || null
  const header = (
    <>
    <PageHeader
      title={t('connectorsPage.title')}
      supporting={t('mcpPage.supporting')}
      actions={!empty && !forbidden && !loadError ? (
        <Button variant="primary" icon="plus" disabled={loading} onClick={openAdd} data-testid="mcp-add">{t('mcpPage.add')}</Button>
      ) : null}
    />
    <ConnectionsTabs current="mcp" />
    </>
  )

  if (forbidden) {
    return (
      <section className="mcp-body" data-testid="mcp-connectors">
        {header}
        <EmptyState variant="unavailable" title={forbidden} testId="mcp-forbidden" />
      </section>
    )
  }

  const enabledCount = (items || []).filter(x => x.enabled).length
  return (
    <section className="mcp-body" data-testid="mcp-connectors">
      {header}

      <OAuthNotices {...oauth} />
      {error && (
        <Callout tone="error" role="alert" testId="mcp-error"
          actions={<Button variant="ghost" size="sm" onClick={() => setError('')}>{t('errors.dismiss')}</Button>}>
          {error}
        </Callout>
      )}
      {note && <Callout tone="ok" role="status">{note}</Callout>}
      {browser.length > 0 && <ImportBanner servers={browser} busy={importing} onImport={importAll} t={t} />}

      {loading && <PageLoading label={t('mcpPage.loading')} />}
      {loadError && <LoadError title={t('mcpPage.loadFailed')} error={loadError} onRetry={load} testId="mcp-load-error" />}

      {empty && (
        <EmptyState
          icon="plug"
          title={t('mcpPage.empty.title')}
          body={t('mcpPage.empty.body')}
          facts={[{ text: t('mcpPage.empty.fact1') }, { text: t('mcpPage.empty.fact2') }, { text: t('mcpPage.empty.fact3') }]}
          actions={(
            <>
              <Button variant="primary" icon="plus" onClick={openAdd} data-testid="mcp-add">{t('mcpPage.add')}</Button>
              <Button variant="ghost" icon="book" href={DOCS} target="_blank" rel="noopener noreferrer">{t('mcpPage.learn')}</Button>
            </>
          )}
          testId="mcp-empty"
        />
      )}

      {items && items.length > 0 && !loadError && (
        <PaneLayout className="mcp-layout">
          <div className="mcp-list-col">
            {items.length >= TOOLBAR_FROM && (
              <div className="ao-toolbar mcp-toolbar" data-testid="mcp-toolbar">
                <SearchField
                  value={query} onChange={setQuery} label={t('mcpPage.toolbar.search')} testId="mcp-search"
                  onKeyDown={(e) => { if (e.key === 'Escape' && query) { e.preventDefault(); setQuery('') } }}
                />
                <Segmented
                  label={t('mcpPage.filter.label')} value={filter} onChange={setFilter} itemTestId="mcp-filter-"
                  options={STATE_FILTERS.map(id => ({ id, label: t(`mcpPage.filter.${id}`), count: view.counts[id] }))}
                />
                {enabledCount > 0 && (
                  <Button size="sm" variant="ghost" icon="refresh" busy={testingAll} disabled={testingAll} onClick={testAll} data-testid="mcp-test-all">
                    {testingAll ? t('mcpPage.toolbar.testingAll') : t('mcpPage.toolbar.testAll')}
                  </Button>
                )}
              </div>
            )}

            {view.rows.length === 0 ? (
              query.trim() ? (
                <EmptyState variant="no-results" title={t('mcpPage.noMatch.title', { query: query.trim() })} body={t('mcpPage.noMatch.body')} testId="mcp-no-match"
                  actions={<Button size="sm" variant="ghost" onClick={() => setQuery('')}>{t('mcpPage.noMatch.clear')}</Button>} />
              ) : (
                <EmptyState variant="no-results" title={t(`mcpPage.filter.none.${filter}`)} testId="mcp-no-match"
                  actions={<Button size="sm" variant="ghost" onClick={() => setFilter('all')}>{t('mcpPage.filter.showAll')}</Button>} />
              )
            ) : (
              <ul className="ao-tiles mcp-list" aria-label={t('mcpPage.title')}>
                {view.rows.map(c => (
                  <ConnectorRow
                    key={c.id}
                    c={c}
                    state={view.states.get(c.id)}
                    check={currentCheck(c, checks)}
                    selected={c.id === detailId}
                    testing={Boolean(testing[c.id])}
                    busy={Boolean(busy[c.id])}
                    onOpen={openDetail}
                    onToggle={toggle}
                    onTest={test}
                    onEdit={openEdit}
                    onReauth={openReauth}
                    onRemove={setToRemove}
                    pluginName={plugins[c.plugin_install] || ''}
                  />
                ))}
              </ul>
            )}
          </div>
          {detail && !loopback && (
            <ConnectorDetails
              key={detail.id}
              c={detail}
              oauth={oauth}
              state={connectorState(detail, currentCheck(detail, checks))}
              check={currentCheck(detail, checks)}
              testing={Boolean(testing[detail.id])}
              busy={Boolean(busy[detail.id])}
              onClose={closeDetail}
              onChatAccess={setChatAccess}
              onToggle={toggle}
              onTest={test}
              onEdit={openEdit}
              onReauth={openReauth}
              onRemove={setToRemove}
              pluginName={plugins[detail.plugin_install] || ''}
            />
          )}
        </PaneLayout>
      )}

      {loopback && (
        <LoopbackSheet login={loopback} onClose={() => setLoopback(null)} onConnected={() => {
          checkAfterLogin.current = loopback.id
          setLoopback(null)
          load()
        }} />
      )}
      {sheet && (
        <ConnectorSheet
          key={sheet.key}
          initial={sheet.form}
          focus={sheet.focus}
          isAdmin={isAdmin}
          items={items || []}
          onSave={save}
          onConnect={(c) => {
            setSheet(null)
            openDetail(c.id)
            oauth.connect(c)
          }}
          onTest={async (c, detectOAuth) => (await test(c, detectOAuth)) || checkRecord(c, { ok: false, error: t('errors.send') })}
          onTurnOn={turnOn}
          onClose={closeSheet}
        />
      )}
      <ConfirmDialog
        open={Boolean(oauth.leaving)}
        danger
        pending={oauth.disconnecting}
        title={oauth.leaving ? t('connectorsPage.oauth.disconnectTitle', { name: oauth.leaving.name }) : ''}
        message={t('connectorsPage.oauth.disconnectText')}
        confirmLabel={t('connectorsPage.oauth.disconnect')}
        pendingLabel={t('connectorsPage.oauth.disconnecting')}
        onConfirm={oauth.disconnect}
        onCancel={() => oauth.setLeaving(null)}
      />
      <ConfirmDialog
        open={Boolean(toRemove)}
        danger
        pending={removing}
        title={toRemove ? t('mcpPage.remove.title', { name: toRemove.name }) : ''}
        message={t('mcpPage.remove.body')}
        confirmLabel={t('mcpPage.remove.confirm')}
        pendingLabel={t('mcpPage.remove.pending')}
        onConfirm={remove}
        onCancel={() => setToRemove(null)}
      />
    </section>
  )
}
