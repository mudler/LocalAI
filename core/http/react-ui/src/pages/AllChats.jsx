/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { chatNotificationsApi, chatsApi } from '../utils/api'
import { useProjectList } from '../hooks/useProjectList'
import { NO_PROJECT, chatsInProject, projectNames } from '../utils/projects'
import { chatFromExport, chatMarkdown, downloadFrom, menuChats } from '../utils/chatThread'
import { copyToClipboard } from '../utils/clipboard'
import { chatAddress, noFilters } from '../utils/chatSearch'
import { CAP_CHAT } from '../utils/capabilities'
import { useModels } from '../hooks/useModels'
import { CHAT_UNDO_MS, useChatDelete, useChatDeleted } from '../hooks/useChatDelete'
import { announceChats } from '../hooks/useRecentChats'
import { useOriginContext } from '../hooks/useOriginContext'
import { attention, needsYouIds, readTab, writeTab } from '../utils/originChats'
import AutomatedChats from '../components/AutomatedChats'
import ChatsList from '../components/ChatsList'
import ConfirmDialog from '../components/ConfirmDialog'
import HomeUndoToast from '../components/home/HomeUndoToast'
import { Button, EmptyState, LoadError, Page, PageHeader, PageLoading, Tabs } from '../components/ui'
import './chat.css'
import '../components/projects/projectchat.css'

// All chats: the chat history on a page of its own, reached from Home and
// from the sidebar's recent chats. It is the list of the Ctrl+K menu of a
// transcript (ChatsList): search over titles and message text, rename, copy,
// export, delete with Undo and Clear all, plus Import. A row opens its
// transcript; New chat opens Home, where a chat starts.
//
// Two tabs. "My chats" lists the chats a person started. "From add-ons and
// automations" lists the others (a connector, a trigger, a job, a page
// started them), grouped by what started them, so a bot's conversations do not
// sit among the person's own. The browser remembers the tab.
const EMPTY_CHATS = []
const searchAll = (text, params) => chatsApi.search(text, 50, params)

export default function AllChats() {
  const navigate = useNavigate()
  const { addToast } = useOutletContext()
  const { t } = useTranslation('chat')
  const { t: tc } = useTranslation('chats')
  const { t: tp } = useTranslation('projects')
  const { models: chatModels } = useModels(CAP_CHAT)
  const [state, setState] = useState({ status: 'loading', chats: [], needsYou: new Set(), error: null })
  // Only this history entry owns the return point; a fresh visit starts empty.
  const [saved] = useState(() => window.history.state?.allChatsReturn)
  const [query, setQuery] = useState(saved?.query || '')
  const [filters, setFilters] = useState(saved?.filters || noFilters)
  const [expanded, setExpanded] = useState(saved?.expanded || {})
  const inputRef = useRef(null)
  const browseRef = useRef(null)
  const browseAnchor = useRef(saved?.browseAnchor)
  const restoreHit = useRef(saved?.hit)
  const [tab, setTabState] = useState(() => saved?.tab || readTab())
  const setTab = (id) => { setTabState(id); writeTab(id) }
  const [confirmDialog, setConfirmDialog] = useState(null)
  const importInputRef = useRef(null)
  // The Project filter and the row labels come from the projects list. When
  // projects are off or the list cannot be read there is no filter and no label.
  const projectList = useProjectList(true)
  const [projectFilter, setProjectFilter] = useState(saved?.projectFilter || '')
  const names = useMemo(() => projectNames(projectList.projects), [projectList.projects])
  const filterOn = projectList.status === 'ready' && projectList.projects.length > 0
  const filtering = filterOn && projectFilter !== ''

  const load = useCallback(async (keep = false) => {
    if (!keep) setState(s => ({ ...s, status: 'loading', error: null }))
    try {
      // Each side has its own limit, so a burst of chats from a connector cannot
      // push a person's chats off the page. The inbox says which of the others
      // wait for the person; a failed read of it or of the others is not an error.
      const [mine, others, inbox] = await Promise.all([
        chatsApi.list(200, 'chat', 'person'),
        chatsApi.list(200, 'chat', 'automated').catch(() => null),
        chatNotificationsApi.list(true, 200).catch(() => null),
      ])
      const seen = new Set()
      const chats = [...(mine.conversations || []), ...(others?.conversations || [])]
        .filter(c => c.kind !== 'subagent' && !seen.has(c.id) && seen.add(c.id))
      setState({ status: 'ready', chats, needsYou: needsYouIds(inbox?.notifications), error: null })
    } catch (error) {
      // A failed refresh keeps the list on screen; a failed first load says so.
      setState(s => (keep && s.status === 'ready' ? s : { status: 'error', chats: [], needsYou: new Set(), error }))
    }
  }, [])
  useEffect(() => { load() }, [load])
  const refresh = useCallback(() => load(true), [load])
  useChatDeleted(refresh)

  const deletes = useChatDelete({
    remove: (id) => chatsApi.delete(id).finally(refresh),
    onFailed: (e) => addToast(e.message || tc('errors.delete'), 'error'),
  })

  const allVisible = useMemo(
    () => menuChats(state.chats).filter(c => c.id !== deletes.pending?.id),
    [state.chats, deletes.pending],
  )
  const mineAll = useMemo(() => allVisible.filter(c => !c.origin), [allVisible])
  const visibleChats = useMemo(() => chatsInProject(mineAll, filterOn ? projectFilter : '', projectList.status === 'ready' ? projectList.projects : null), [mineAll, projectFilter, filterOn, projectList.status, projectList.projects])
  const automatedChats = useMemo(() => allVisible.filter(c => c.origin), [allVisible])
  const originCtx = useOriginContext(automatedChats.length > 0)
  const { waiting } = attention(automatedChats, state.needsYou)
  // The tabs appear once there is a second list to show.
  const showTabs = automatedChats.length > 0 || tab === 'automated'
  // The sidebar's recent chats follow this list.
  useEffect(() => { if (state.status === 'ready') announceChats(mineAll) }, [mineAll, state.status])

  const rememberBrowse = useCallback(() => {
    if (browseRef.current?.hidden) return
    const pane = browseRef.current?.querySelector('.cx-menu__list, .ac-automated-panel')
    if (!pane) return
    const bounds = pane.getBoundingClientRect()
    const rows = pane.querySelectorAll('[data-browse-chat]')
    const row = Array.from(rows).find(el => {
      const rect = el.getBoundingClientRect()
      return rect.bottom > bounds.top && rect.top < bounds.bottom
    })
    if (row) browseAnchor.current = row.dataset.browseChat
  }, [])

  useEffect(() => {
    const shortcut = e => {
      if (e.defaultPrevented || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || e.key.toLowerCase() !== 'k') return
      if (document.querySelector('[aria-modal="true"], dialog[open]')) return
      e.preventDefault()
      rememberBrowse()
      inputRef.current?.focus()
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [rememberBrowse])

  // Back/Forward can revisit the same entry more than once. Only an edit
  // invalidates its return point; mounting the page must not consume it.
  const forgetReturn = () => {
    restoreHit.current = null
    if (!window.history.state?.allChatsReturn) return
    const next = { ...window.history.state }
    delete next.allChatsReturn
    window.history.replaceState(next, '')
  }
  const changeFilters = value => {
    forgetReturn()
    setFilters(value)
  }
  const changeQuery = value => {
    if (!query.trim() && value.trim() && !browseAnchor.current) rememberBrowse()
    if (!value.trim()) setFilters(noFilters)
    forgetReturn()
    setQuery(value)
  }

  useLayoutEffect(() => {
    if (query.trim() || state.status !== 'ready' || !browseAnchor.current) return
    const row = browseRef.current?.querySelector(`[data-browse-chat="${CSS.escape(browseAnchor.current)}"]`)
    row?.scrollIntoView({ block: 'nearest' })
    browseAnchor.current = null
  }, [query, state.status])

  const openHit = (id, opts) => {
    const snapshot = { query, filters, tab, projectFilter, expanded, browseAnchor: browseAnchor.current, hit: `${id}:${opts?.seq || 0}` }
    window.history.replaceState({ ...window.history.state, allChatsReturn: snapshot }, '')
    navigate(chatAddress(id, opts))
  }
  const rename = async (id, title) => {
    try {
      await chatsApi.update(id, { title })
    } catch (e) {
      addToast(e.message, 'error')
    }
    refresh()
  }

  const copyChat = async (c) => {
    try {
      const { messages } = await chatsApi.messages(c.id)
      const server = state.chats.find(x => x.id === c.id) || { title: c.name, model: c.model }
      const ok = await copyToClipboard(chatMarkdown(server, messages || []))
      addToast(ok ? t('toasts.chatCopied') : t('toasts.copyFailed'), ok ? 'success' : 'error', ok ? 2000 : 3000)
    } catch (e) {
      addToast(e.message, 'error')
    }
  }

  // A JSON export becomes a new chat. The file keeps its model unless this
  // server does not have it: then the chat gets the first chat model here.
  const importChatFile = async (e) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    try {
      const exported = chatFromExport(await file.text())
      if (!exported) throw new Error(t('toasts.notAChat'))
      const known = chatModels.some(m => m.id === exported.model)
      const conv = await chatsApi.importChat(exported, known ? '' : (chatModels[0]?.id || ''))
      addToast(t('toasts.imported', { title: conv.title || tc('list.untitled') }), 'success', 2500)
      navigate(`/app/chats/${encodeURIComponent(conv.id)}`)
    } catch (err) {
      addToast(t('toasts.importFailed', { message: err.message }), 'error')
    }
  }

  // With a Project filter on, the action deletes exactly the chats shown and
  // the dialog says so; without one it is the old "delete all".
  const shownIn = projectFilter === NO_PROJECT ? tp('filter.none') : (names[projectFilter] || '')
  const promptDeleteAll = () => setConfirmDialog({
    title: filtering ? t('deleteShownDialog.title') : t('deleteAllDialog.title'),
    message: filtering ? t('deleteShownDialog.message', { count: visibleChats.length, project: shownIn }) : t('deleteAllDialog.message'),
    confirmLabel: filtering ? t('deleteShownDialog.confirm') : t('deleteAllDialog.confirm'),
    danger: true,
    onConfirm: async () => {
      setConfirmDialog(null)
      for (const c of visibleChats) {
        try { await chatsApi.delete(c.id) } catch (err) { addToast(err.message || tc('errors.delete'), 'error'); break }
      }
      refresh()
    },
  })

  return (
    <Page className="ac-page" data-testid="all-chats-page">
      <PageHeader
        title={t('allChats.title')}
        supporting={t('allChats.supporting')}
        actions={(
          <Button size="sm" icon="import" onClick={() => importInputRef.current?.click()} data-testid="all-chats-import">
            {t('menu.importChat')}
          </Button>
        )}
      />
      <div className="cx-menu cx-menu--inline" data-testid="all-chats-search">
        <ChatsList
          idPrefix="all-chats-search"
          chats={EMPTY_CHATS}
          pageSearch={{ loadedChats: allVisible, query, setQuery: changeQuery, filters, setFilters: changeFilters, inputRef, restoreHit }}
          onSelect={openHit}
          onSearch={searchAll}
          onNew={() => navigate('/app')}
          projectNames={names}
        />
      </div>
      <div className="ac-browse" ref={browseRef} hidden={Boolean(query.trim())}>
        {state.status === 'ready' && showTabs && (
          <Tabs
            className="ac-tabs"
            label={t('allChats.tabsLabel')}
            idPrefix="all-chats"
            value={tab}
            onChange={setTab}
            testId="all-chats-tabs"
            itemTestId="all-chats-tab-"
            items={['mine', 'automated'].map(id => ({
              id,
              label: t(`allChats.tab.${id}`),
              count: id === 'mine' ? mineAll.length : automatedChats.length,
              countTestId: `all-chats-count-${id}`,
              after: id === 'automated' && waiting > 0 && (
                <span className="dk-badge dk-badge--count dk-badge--warn" data-testid="all-chats-waiting" title={t('allChats.automated.waitingCount', { count: waiting })} aria-label={t('allChats.automated.waitingCount', { count: waiting })}>{waiting}</span>
              ),
            }))}
          />
        )}
        {state.status === 'loading' && <PageLoading />}
        {state.status === 'error' && (
          <LoadError title={t('allChats.loadFailed')} error={state.error} onRetry={() => load()} nothingChanged={false} />
        )}
        {state.status === 'ready' && tab === 'automated' && (
          <div className="ac-automated-panel" role={showTabs ? 'tabpanel' : undefined} id="all-chats-panel-automated" aria-labelledby="all-chats-tab-automated">
            <AutomatedChats
              chats={automatedChats}
              open={expanded}
              setOpen={setExpanded}
              ctx={originCtx}
              needsYou={state.needsYou}
              onOpen={(id) => navigate(`/app/chats/${encodeURIComponent(id)}`)}
              onDelete={(c) => deletes.request({ id: c.id, name: c.name || tc('list.untitled') })}
            />
          </div>
        )}
        {state.status === 'ready' && tab === 'mine' && filterOn && mineAll.length > 0 && (
          <div className="ac-filter" data-testid="all-chats-filter">
            <div className="dk-select-wrap">
              <select
                className="dk-select"
                aria-label={tp('filter.label')}
                value={projectFilter}
                onChange={(e) => setProjectFilter(e.target.value)}
                data-testid="all-chats-project-filter"
              >
                <option value="">{tp('filter.all')}</option>
                <option value={NO_PROJECT}>{tp('filter.none')}</option>
                {projectList.projects.filter(p => p.status !== 'broken').map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </div>
          </div>
        )}
        {state.status === 'ready' && tab === 'mine' && visibleChats.length === 0 && mineAll.length > 0 && !deletes.pending && (
          <div data-testid="all-chats-filter-empty">
            <p className="dk-hint">{tp('filter.empty')}</p>
            <Button size="sm" onClick={() => setProjectFilter('')}>{tp('filter.all')}</Button>
          </div>
        )}
        {state.status === 'ready' && tab === 'mine' && mineAll.length === 0 && !deletes.pending && (
          <EmptyState
            testId="all-chats-empty"
            title={t('allChats.emptyTitle')}
            body={t('allChats.emptyBody')}
            actions={<Button variant="primary" icon="chat" onClick={() => navigate('/app')}>{t('allChats.start')}</Button>}
          />
        )}
        {state.status === 'ready' && tab === 'mine' && (visibleChats.length > 0 || deletes.pending) && (
          <div className="cx-menu cx-menu--inline" role={showTabs ? 'tabpanel' : undefined} id="all-chats-panel-mine" aria-labelledby={showTabs ? 'all-chats-tab-mine' : undefined} data-testid="all-chats-list">
            <ChatsList
              chats={visibleChats}
              idPrefix="all-chats"
              onSelect={(id, opts) => navigate(chatAddress(id, opts))}
              browseOnly
              onDelete={(c) => deletes.request({ id: c.id, name: c.name || tc('list.untitled') })}
              onDeleteAll={promptDeleteAll}
              onRename={rename}
              onExport={(c) => downloadFrom(chatsApi.exportUrl(c.id, 'markdown'))}
              onCopyChat={copyChat}
              projectNames={names}
              filtered={filtering}
            />
          </div>
        )}
      </div>
      <input ref={importInputRef} type="file" accept=".json,application/json" hidden onChange={importChatFile} data-testid="chat-import-input" />
      {deletes.pending && (
        <HomeUndoToast
          key={deletes.pending.id}
          message={t('menu.deleted', { title: deletes.pending.name })}
          onUndo={deletes.undo}
          onExpire={deletes.commit}
          duration={CHAT_UNDO_MS}
          undoLabel={t('menu.undo')}
          dismissLabel={t('menu.dismiss')}
          testId="chat-undo-toast"
        />
      )}
      <ConfirmDialog
        open={!!confirmDialog}
        title={confirmDialog?.title}
        message={confirmDialog?.message}
        confirmLabel={confirmDialog?.confirmLabel}
        danger={confirmDialog?.danger}
        onConfirm={confirmDialog?.onConfirm}
        onCancel={() => setConfirmDialog(null)}
      />
    </Page>
  )
}
