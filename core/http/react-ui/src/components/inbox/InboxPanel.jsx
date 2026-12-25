/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { useAuth } from '../../context/AuthContext'
import { useActivitySummary } from '../../hooks/useActivityFeed'
import { usePendingChanges } from '../../hooks/usePendingChanges'
import { useApprovals } from '../../hooks/useApprovals'
import { disablePush, enablePush, pushState } from '../../utils/chatPush'
import { relativeDate } from '../../utils/fileBrowser'
import { cssVars } from '../../utils/modelLedger'
import { settingsApi } from '../../utils/api'
import { diskActionsOf } from '../../utils/promptCache'
import {
  addonOf, bodyOf, failed, filterItems, groupByDay, iconOf, linkDisabled, runItemKind, runProgressOf, sourceOf, targetOf, textOf, toneOf,
} from '../../utils/inbox'
import { isPending } from '../../utils/updates'
import { useUpdates } from '../../contexts/UpdatesContext'
import { openingTab } from '../../utils/opsActivity'
import { useListedAddons } from '../../addons/useAddonRegistry'
import { apiUrl } from '../../utils/basePath'
import { AppIcon } from '../addons/AddonBits'
import { localizedText } from '../addons/addonState'
import ActionMenu from '../ActionMenu'
import { useReclaimFlow } from '../settings/ReclaimFlow'
import ActivityTab from './ActivityTab'
import ApprovalsWaiting from './ApprovalsWaiting'
import { WaitingRow } from '../addons/WaitingChanges'
import Icon from '../Icon'
import { Button, Callout, EmptyState, LoadError, Segmented, SkeletonRows, Tabs } from '../ui'
import './inbox.css'

// How long a notification that just came in keeps its highlight.
const FRESH_MS = 4000

// The add-on changes that wait for the person's confirmation, at the head of
// the notifications: each with the Review and confirm button that opens the
// add-on's approval, as on the Add-ons page. They run out after five minutes,
// so they are not a link to another page. Nothing is drawn while none waits.
function AddonWaiting({ rows, tc }) {
  const { t } = useTranslation('addons')
  const titleId = useId()
  if (!rows || rows.length === 0) return null
  return (
    <section className="nx-awaiting" data-testid="inbox-addon-waiting" aria-labelledby={titleId}>
      <span className="nx-tile nx-tile--warn" aria-hidden="true"><Icon name="edit" /></span>
      <span className="nx-awaiting__text">
        <h3 id={titleId} className="nx-item__title nx-awaiting__title">{t('waiting.title', { count: rows.length })}</h3>
        <span className="nx-item__body">{t('waiting.supporting')}</span>
      </span>
      <ul className="nx-awaiting__list">
        {rows.map(p => <WaitingRow key={p.id} proposal={p} t={t} tc={tc} cls="nx-awaiting" testId="inbox-addon-waiting-row" />)}
      </ul>
    </section>
  )
}

// Browser notifications: a button that asks for permission and subscribes the
// browser, or says why it cannot.
function PushSwitch({ t }) {
  const [state, setState] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    let live = true
    pushState().then((s) => { if (live) setState(s) })
    return () => { live = false }
  }, [])
  if (!state || state === 'unsupported') return null
  if (state === 'denied') return <p className="nx-foot__note">{t('inbox.pushDenied')}</p>
  const toggle = async () => {
    setError('')
    try {
      setState(state === 'on' ? await disablePush() : await enablePush())
    } catch (e) {
      setError(e?.status === 409 ? t('inbox.pushUnavailable') : (e?.message || t('errors.send')))
    }
  }
  return (
    <>
      <Button variant="ghost" size="sm" icon={state === 'on' ? 'eye-off' : 'broadcast'} onClick={toggle}>
        {state === 'on' ? t('inbox.pushOff') : t('inbox.pushOn')}
      </Button>
      {error && <p className="nx-foot__note nx-foot__note--error" role="alert">{error}</p>}
    </>
  )
}

// The way to the Updates page, for an administrator, with the number of
// updates there: the same count as the page's own sentence.
function UpdatesJump({ updates, t, onGo }) {
  const pending = (updates.rows || []).filter(isPending).length
  return (
    <div className="nx-jump" data-testid="inbox-open-updates">
      <Button variant="ghost" size="sm" iconEnd="arrow-right" to="/app/updates" onClick={onGo} data-testid="inbox-open-updates-link">{t('inbox.openUpdates')}</Button>
      <span className="nx-foot__note" data-testid="inbox-updates-count">
        {pending > 0 ? t('inbox.updatesPending', { count: pending }) : t('inbox.updatesNone')}
      </span>
    </div>
  )
}

// When, as the list says it: under Today how long ago, under Yesterday the
// time, under Earlier the date and time. The exact date is the tooltip.
function whenText(iso, day, locale) {
  const rel = relativeDate(iso, { locale })
  const at = Date.parse(iso || '')
  if (!at || day === 'today') return rel
  const opts = day === 'yesterday' ? { timeStyle: 'short' } : { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }
  try {
    return { label: new Intl.DateTimeFormat(locale, opts).format(at), exact: rel.exact }
  } catch {
    return rel
  }
}

// One notification: the row opens what it is about and marks it read; the
// actions on the right mark it read or delete it.
function InboxItem({ n, day, t, locale, fresh, busy, chatsOn, addons, diskFlow, onOpen, onRead, onDelete, onAct }) {
  const id = useId()
  const when = whenText(n.created, day, locale)
  const isFailed = failed(n)
  const target = targetOf(n, chatsOn)
  const noChats = linkDisabled(n, chatsOn)
  const source = sourceOf(n)
  // An add-on item is marked with the add-on as this server knows it: the name
  // and icon of the apps list, or the name the server stored with the item.
  const from = addonOf(n)
  const app = from ? addons.find(a => a.id === from.id) : null
  const fromName = from ? (app && localizedText(app, 'title', locale)) || from.name : ''
  const text = textOf(n, t, locale)
  const body = bodyOf(n, text)
  const name = n.read ? text.title : t('inbox.itemUnread', { title: text.title })
  const cls = ['nx-item', !n.read && 'is-unread', isFailed && 'is-failed', fresh && 'is-fresh'].filter(Boolean).join(' ')
  // An update run: the live item has a bar, and both say where they lead.
  const run = runItemKind(n)
  const progress = runProgressOf(n)
  // The buttons of a disk space item: free space now, turn the reclaim on, or
  // open a page. They sit under the row, not inside it: a button in a button.
  const acts = diskActionsOf(n)
  return (
    <li className={cls} data-testid="inbox-item" data-id={n.id} data-read={n.read ? 'true' : 'false'}>
      <button
        type="button"
        className="nx-item__main"
        data-testid="inbox-open"
        aria-label={name}
        aria-describedby={`${id}-body ${id}-meta`}
        onClick={() => onOpen(n)}
      >
        {from
          ? <span className="nx-tile nx-tile--addon" aria-hidden="true" data-testid="inbox-addon-icon"><AppIcon src={app?.icon ? apiUrl(app.icon) : ''} id={from.id} name={fromName} size={32} /></span>
          : <span className={`nx-tile nx-tile--${toneOf(n)}`} aria-hidden="true"><Icon name={iconOf(n)} /></span>}
        <span className="nx-item__text">
          <span className="nx-item__title">{text.title}</span>
          {body && (
            <span id={`${id}-body`} className={isFailed ? 'nx-item__reason' : 'nx-item__body'}>
              {isFailed && <Icon name="alert-circle" className="nx-item__reason-icon" />}
              <span className="nx-item__clamp">{body}</span>
            </span>
          )}
          {progress != null && (
            <span
              className="nx-op__track nx-item__bar"
              role="progressbar"
              aria-valuenow={progress}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-label={t('inbox.runProgress', { title: text.title })}
              data-testid="inbox-run-progress"
            >
              <span className="nx-op__fill" style={cssVars({ '--op-w': `${progress}%` })} />
            </span>
          )}
          <span id={`${id}-meta`} className="nx-item__meta">
            <time dateTime={n.created} title={when.exact}>{run === 'live' ? t('inbox.runStarted', { when: when.label }) : when.label}</time>
            <span aria-hidden="true">·</span>
            {run
              ? <strong className="nx-item__run" data-testid="inbox-run-link">{run === 'live' ? t('inbox.viewProgress') : t('inbox.seeRun')}</strong>
              : from
                ? <span data-testid="inbox-addon-name">{t('inbox.source.addon', { name: fromName })}</span>
                : <span>{t(`inbox.source.${source}`)}</span>}
            {target && <Icon name="arrow-right" className="nx-item__go" />}
            {noChats && <><span aria-hidden="true">·</span><span data-testid="inbox-chats-off">{t('inbox.chatsOff')}</span></>}
          </span>
        </span>
        {!n.read && <span className="nx-item__dot" aria-hidden="true" />}
      </button>
      {acts.length > 0 && (
        <span className="nx-item__do" data-testid="inbox-item-actions">
          {acts.map(a => a.kind === 'link'
            ? <Button key={a.id} size="sm" variant="ghost" to={a.to} data-testid={`inbox-action-${a.id}`} onClick={() => onAct(n, a)}>{a.label}</Button>
            : <Button key={a.id} size="sm" disabled={busy || (a.kind === 'reclaim' && diskFlow.planning)} data-testid={`inbox-action-${a.id}`} onClick={() => onAct(n, a)}>{a.label}</Button>)}
        </span>
      )}
      <span className="nx-item__acts">
        {!n.read && (
          <Button
            variant="ghost" size="sm" icon="check" className="nx-act"
            data-testid="inbox-mark-read" aria-label={t('inbox.markRead')} title={t('inbox.markRead')}
            disabled={busy} onClick={() => onRead(n)}
          />
        )}
        <Button
          variant="ghost" size="sm" icon="trash" className="nx-act nx-act--danger"
          data-testid="inbox-delete" aria-label={t('inbox.delete')} title={t('inbox.delete')}
          disabled={busy} onClick={() => onDelete(n)}
        />
      </span>
    </li>
  )
}

// The panel of the notification inbox, opened from the navbar entry or the bell
// of the phone header (contexts/InboxContext.jsx): a popover beside the sidebar
// on a wide screen, a sheet over the bottom of the screen on a phone. It is
// drawn only while open, so the language file and the code of this chunk load
// on the first opening. The trigger that opened it (anchorEl) places it and is
// ignored by the click-outside rule, so a second click on it closes the panel.
export default function InboxPanel({ inbox, addonWaiting = [], anchorEl, onClose, opsOnly = false, chatsOn = true }) {
  const { t, i18n } = useTranslation('chats')
  const navigate = useNavigate()
  const titleId = useId()
  const [error, setError] = useState('')
  // confirm: '' (none), 'all' or 'read': which clear the person is asked to confirm.
  const [confirm, setConfirm] = useState('')
  const [done, setDone] = useState('')
  const [busy, setBusy] = useState(false)
  const [fresh, setFresh] = useState(() => new Set())
  // opsOnly: there is no inbox. The panel is the Activity pane alone, and
  // nothing here asks the server for notifications. The change proposals are a
  // part of the chats: without them nothing asks for those either.
  const waiting = usePendingChanges({ enabled: !opsOnly && chatsOn })
  // The requests of automations that wait for this person, own or of a shared project.
  const approvals = useApprovals({ enabled: !opsOnly && chatsOn })
  const panelRef = useRef(null)
  // The names and icons of the add-ons that sent something.
  const addons = useListedAddons()

  // Administrators get a second tab, Activity, for the operations (installs,
  // updates, removals). Everyone else has the panel as it always was, with no
  // tabs. The panel opens on Activity when something runs, waits or failed, and
  // on Notifications otherwise; a tab picked by hand holds while it stays open.
  const { isAdmin } = useAuth()
  const ops = useActivitySummary()
  const updates = useUpdates()
  const [tab, setTab] = useState(() => (isAdmin ? openingTab(ops) : 'notifications'))
  const tabs = isAdmin && !opsOnly
  const onNotifications = !opsOnly && (!tabs || tab === 'notifications')
  const pickTab = (next) => { setConfirm(''); setTab(next) }
  const tabLabels = { notifications: t('inbox.tabs.notifications'), activity: t('inbox.tabs.activity') }
  const activityBadge = ops.failed ? ops.failedCount : ops.count

  // Beside the sidebar, the bottom edge on the entry that opened it. The
  // numbers go in as custom properties so the stylesheet owns the layout; on a
  // phone the sheet ignores them.
  useLayoutEffect(() => {
    const place = () => {
      const el = panelRef.current
      if (!el || !anchorEl?.isConnected) return
      const rect = anchorEl.getBoundingClientRect()
      const side = anchorEl.closest('.sidebar')?.getBoundingClientRect()
      el.style.setProperty('--nx-left', `${Math.round((side ? side.right : rect.right) + 8)}px`)
      el.style.setProperty('--nx-bottom', `${Math.max(8, Math.round(window.innerHeight - rect.bottom))}px`)
    }
    place()
    window.addEventListener('resize', place)
    return () => window.removeEventListener('resize', place)
  }, [anchorEl])

  // The panel floats over the page: a click outside or Esc closes it. A click
  // on a trigger belongs to the trigger, which toggles; a click in the panel's
  // own menu (drawn at the end of the page) is not outside.
  useEffect(() => {
    const onDown = (e) => {
      if (panelRef.current?.contains(e.target)) return
      if (e.target?.closest?.('.popover, [data-inbox-trigger], .dk-toast-region, .dk-veil')) return
      onClose(false)
    }
    const onKey = (e) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      // Esc first backs out of a question, then closes the panel.
      if (confirm) setConfirm('')
      else onClose(true)
    }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [confirm, onClose])

  // Opening reads the list again, so a failure since the last read shows, and
  // moves focus into the panel.
  useEffect(() => {
    if (!opsOnly) inbox.refresh()
    panelRef.current?.focus({ preventScroll: true })
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  }, [])

  // New arrivals keep a highlight for a few seconds. The announcement is the
  // provider's, so it is made once whichever page is open.
  useEffect(() => {
    const list = inbox.arrived || []
    if (list.length === 0) return undefined
    setFresh(new Set(list.map(n => n.id)))
    const timer = setTimeout(() => setFresh(new Set()), FRESH_MS)
    return () => clearTimeout(timer)
  }, [inbox.arrived])

  const shown = useMemo(() => filterItems(inbox.items, inbox.filter), [inbox.items, inbox.filter])
  const groups = useMemo(() => groupByDay(shown), [shown])

  // A failed mark or delete shows in the panel; the list is as the server has it.
  const attempt = async (call) => {
    setError('')
    setDone('')
    setBusy(true)
    try { await call() } catch (e) { setError(e?.message || t('errors.send')) } finally { setBusy(false) }
  }

  // The actions of a disk space item. "Free space now" opens the dry run and
  // the confirmation; the setting action saves the one switch it names.
  const diskFlow = useReclaimFlow({
    notify: (message, type) => (type === 'error' ? (setDone(''), setError(message)) : (setError(''), setDone(message))),
    onDone: () => inbox.refresh(),
  })
  const actOn = async (n, a) => {
    if (!n.read) inbox.markRead([n.id]).catch(() => {})
    if (a.kind === 'link') { onClose(false); return }
    if (a.kind === 'reclaim') { setError(''); setDone(''); await diskFlow.start(); return }
    if (a.kind === 'setting') {
      await attempt(async () => {
        await settingsApi.save({ [a.key]: a.value })
        setDone(t('inbox.diskReclaimOn', { defaultValue: 'Automatic reclaim is on.' }))
      })
    }
  }

  const openItem = async (n) => {
    if (!n.read) await inbox.markRead([n.id]).catch(() => {})
    const target = targetOf(n, chatsOn)
    if (target) {
      onClose(false)
      navigate(target)
    }
  }

  const readCount = Math.max(0, inbox.total - inbox.unread)
  const clear = (readOnly) => attempt(async () => {
    const n = await inbox.clear(readOnly)
    setConfirm('')
    setDone(t('inbox.cleared', { count: n }))
  })
  const askClear = (which) => { setDone(''); setConfirm(which) }

  // Arrows move between the items, Home and End jump, Delete removes the
  // focused one and keeps focus in the list.
  const onPanelKey = (e) => {
    if (e.defaultPrevented || e.target?.closest?.('[role="menu"]')) return
    const rows = Array.from(panelRef.current?.querySelectorAll('.nx-item__main') || [])
    if (!onNotifications || rows.length === 0) return
    const at = rows.indexOf(document.activeElement)
    const go = (i) => { e.preventDefault(); rows[Math.max(0, Math.min(rows.length - 1, i))].focus() }
    if (e.key === 'ArrowDown') go(at < 0 ? 0 : at + 1)
    else if (e.key === 'ArrowUp') go(at < 0 ? rows.length - 1 : at - 1)
    else if (e.key === 'Home' && at >= 0) go(0)
    else if (e.key === 'End' && at >= 0) go(rows.length - 1)
    else if ((e.key === 'Delete' || e.key === 'Backspace') && at >= 0) {
      e.preventDefault()
      const n = shown[at]
      if (!n) return
      attempt(async () => {
        await inbox.remove([n.id])
        requestAnimationFrame(() => {
          const next = Array.from(panelRef.current?.querySelectorAll('.nx-item__main') || [])
          ;(next[Math.min(at, next.length - 1)] || panelRef.current)?.focus()
        })
      })
    }
  }

  const filters = [
    { id: 'all', label: t('inbox.filterAll') },
    { id: 'unread', label: t('inbox.filterUnread') },
    { id: 'failed', label: t('inbox.filterFailed') },
  ]
  const menu = [
    { key: 'read', icon: 'broom', label: t('inbox.clearRead'), disabled: readCount === 0, onClick: () => askClear('read') },
    { key: 'all', icon: 'trash', label: t('inbox.clearAll'), danger: true, disabled: inbox.total === 0, onClick: () => askClear('all') },
  ]
  const firstLoad = inbox.status === 'loading' && inbox.items.length === 0
  const failedLoad = inbox.status === 'error'
  const ready = !firstLoad && !(failedLoad && inbox.items.length === 0)

  let empty = null
  if (ready && shown.length === 0) {
    if (inbox.filter === 'unread') {
      empty = <EmptyState variant="no-results" icon="check-circle" level={3} title={t('inbox.caughtUpTitle')} body={t('inbox.caughtUpBody')} testId="inbox-caught-up" />
    } else if (inbox.filter === 'failed') {
      empty = <EmptyState variant="no-results" icon="check-circle" level={3} title={t('inbox.noFailedTitle')} body={t('inbox.noFailedBody')} testId="inbox-no-failed" />
    } else {
      empty = <EmptyState variant="no-results" icon="inbox" level={3} title={t('inbox.emptyTitle')} body={chatsOn ? t('inbox.emptyBody') : t('inbox.emptyBodyNoChats')} testId="inbox-empty" />
    }
  }

  return (
    <>
      <div className="nx-scrim" aria-hidden="true" onClick={() => onClose(true)} />
      <div
        className="nx-panel"
        role="dialog"
        aria-labelledby={titleId}
        tabIndex={-1}
        ref={panelRef}
        onKeyDown={onPanelKey}
        data-testid="inbox-panel"
      >
        <header className={`nx-head${tabs ? ' nx-head--tabs' : ''}`}>
          <div className="nx-head__row">
            <h2 id={titleId} className="nx-head__title">{opsOnly ? t('inbox.tabs.activity') : t('inbox.title')}</h2>
            {!opsOnly && inbox.unread > 0 && <span className="nx-head__count">{t('inbox.unread', { count: inbox.unread })}</span>}
            <span className="nx-head__acts">
              {onNotifications && (
                <span data-testid="inbox-menu">
                  <ActionMenu items={menu} ariaLabel={t('inbox.more')} compact />
                </span>
              )}
              <Button variant="ghost" size="sm" icon="close" className="nx-head__close" aria-label={t('inbox.close')} onClick={() => onClose(true)} />
            </span>
          </div>
          {tabs && (
            <Tabs
              className="nx-tabs"
              label={t('inbox.tabs.label')}
              idPrefix={titleId}
              value={tab}
              onChange={pickTab}
              testId="inbox-tabs"
              itemTestId="inbox-tab-"
              items={['notifications', 'activity'].map(id => ({
                id,
                label: tabLabels[id],
                ...(id === 'activity' && activityBadge > 0 ? { count: activityBadge, countTone: ops.failed ? 'error' : 'accent', countHidden: true, countTestId: 'inbox-tab-activity-count' } : {}),
              }))}
            />
          )}
        </header>
        {onNotifications && (inbox.total > 0 || inbox.filter !== 'all') && <div className="nx-tools">
          <Segmented
            className="nx-filter"
            label={t('inbox.filterLabel')}
            value={inbox.filter}
            onChange={(f) => { setConfirm(''); inbox.setFilter(f) }}
            options={filters}
            itemTestId="inbox-filter-"
          />
          <Button variant="ghost" size="sm" icon="check" className="nx-mark-all" disabled={inbox.unread === 0 || busy} onClick={() => attempt(() => inbox.markAllRead())} data-testid="inbox-mark-all">
            {t('inbox.markAll')}
          </Button>
        </div>}
        {onNotifications && confirm && inbox.total > 0 && (
          <Callout
            tone="warn"
            className="nx-confirm"
            role="alertdialog"
            aria-labelledby={`${titleId}-confirm`}
            testId="inbox-confirm"
            actions={(
              <>
                <Button variant="danger" size="sm" data-testid="inbox-confirm-yes" autoFocus busy={busy} onClick={() => clear(confirm === 'read')}>
                  {confirm === 'read' ? t('inbox.clearRead') : t('inbox.clearAll')}
                </Button>
                {confirm === 'all' && readCount > 0 && readCount < inbox.total && (
                  <Button size="sm" data-testid="inbox-confirm-read" onClick={() => setConfirm('read')}>{t('inbox.onlyRead', { count: readCount })}</Button>
                )}
                <Button variant="ghost" size="sm" onClick={() => setConfirm('')}>{t('inbox.cancel')}</Button>
              </>
            )}
          >
            <span id={`${titleId}-confirm`}>{confirm === 'read' ? t('inbox.confirmRead', { count: readCount }) : t('inbox.confirmAll', { count: inbox.total })}</span>
          </Callout>
        )}
        {isAdmin && (
          // Kept mounted while the other tab shows, so a cancel waiting for its
          // undo does not become final by a click on a tab.
          <div
            className="nx-body"
            {...(tabs ? { role: 'tabpanel', id: `${titleId}-panel-activity`, 'aria-labelledby': `${titleId}-tab-activity` } : {})}
            hidden={onNotifications}
            data-testid="inbox-pane-activity"
          >
            <ActivityTab onClose={onClose} />
          </div>
        )}
        {onNotifications && <div
          className="nx-body"
          {...(tabs ? { role: 'tabpanel', id: `${titleId}-panel-notifications`, 'aria-labelledby': `${titleId}-tab-notifications` } : {})}
        >
          <ApprovalsWaiting approvals={approvals} />
          <AddonWaiting rows={addonWaiting} tc={t} />
          {waiting.count > 0 && (
            <button
              type="button" className="nx-waiting" data-testid="inbox-proposals"
              onClick={() => { onClose(false); navigate('/app/chats/proposals') }}
            >
              <span className="nx-tile nx-tile--accent" aria-hidden="true"><Icon name="edit" /></span>
              <span className="nx-waiting__text">
                <span className="nx-item__title">{t('inbox.proposalsWaiting', { count: waiting.count })}</span>
                <span className="nx-item__body">{t('inbox.proposalsBody')}</span>
              </span>
              <Icon name="arrow-right" className="nx-item__go" />
            </button>
          )}
          {done && <p className="nx-note nx-note--ok" role="status" data-testid="inbox-done"><Icon name="check-circle" />{done}</p>}
          {error && <p className="nx-note nx-note--error" role="alert"><Icon name="alert-circle" />{error}</p>}
          {failedLoad && (
            <LoadError className="nx-load-error" title={t('inbox.loadError')} error={inbox.error} onRetry={() => inbox.refresh()} testId="inbox-load-error" />
          )}
          {firstLoad && <SkeletonRows count={4} />}
          {approvals.items.length === 0 && empty}
          {ready && inbox.filter === 'all' && inbox.unread === 0 && shown.length > 0 && (
            <p className="nx-note" data-testid="inbox-caught-up-note"><Icon name="check-circle" />{t('inbox.caughtUp')}</p>
          )}
          {groups.map(g => (
            <section key={g.day} className="nx-group" aria-labelledby={`${titleId}-${g.day}`}>
              <h3 id={`${titleId}-${g.day}`} className="nx-day">{t(`inbox.day.${g.day}`)}</h3>
              <ul className="nx-list">
                {g.items.map(n => (
                  <InboxItem
                    key={n.id} n={n} day={g.day} t={t} locale={i18n.language} fresh={fresh.has(n.id)} busy={busy} chatsOn={chatsOn} addons={addons}
                    diskFlow={diskFlow} onAct={actOn}
                    onOpen={openItem}
                    onRead={(x) => attempt(() => inbox.markRead([x.id]))}
                    onDelete={(x) => attempt(() => inbox.remove([x.id]))}
                  />
                ))}
              </ul>
            </section>
          ))}
          {inbox.filter !== 'failed' && inbox.items.length > 0 && inbox.items.length < inbox.listTotal && (
            <div className="nx-more">
              <span>{t('inbox.showing', { shown: inbox.items.length, total: inbox.listTotal })}</span>
              <Button variant="ghost" size="sm" icon="chevron-down" data-testid="inbox-more" disabled={busy} onClick={() => attempt(() => inbox.showMore())}>{t('inbox.showMore')}</Button>
            </div>
          )}
        </div>}
        <footer className="nx-foot">
          {isAdmin && updates && updates.enabled && <UpdatesJump updates={updates} t={t} onGo={() => onClose(false)} />}
          {onNotifications && <PushSwitch t={t} />}
        </footer>
      </div>
      {diskFlow.dialog}
    </>
  )
}
