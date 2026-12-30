/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, Navigate, useLocation, useNavigate, useOutletContext, useParams, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from '../components/Icon'
import ConfirmDialog from '../components/ConfirmDialog'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'
import { Button, Callout, EmptyState, LoadError, Notice, Page, PageLoading, StatusChip, Tabs } from '../components/ui'
import { useHubAuth } from '../components/hub/useHubAuth'
import { FEATURE_REPLICATION } from '../utils/capabilities'
import { useAuth } from '../context/AuthContext'
import { addonsApi, addonsCatalog } from '../utils/addonsClient'
import { apiUrl } from '../utils/basePath'
import { navigationItems } from '../addons/registryState'
import { controlsOf, hasAddonSettings } from '../addons/hostControls'
import { attentionItems, storedConnections, setupStatus } from '../addons/delegationModel'
import { useAddonRegistry } from '../addons/useAddonRegistry'
import { validSetupRole } from '../addons/setupEvents'
import { ADDON_TABS, resolveAddonTab } from '../utils/addonSettings'

import { forgetSetupPrompt } from '../utils/setupPrompt'
import { useAddonConnections } from '../hooks/useAddonConnections'
import { AppIcon, StateChip, UnknownNotice, UpdateChip, VersionText } from '../components/addons/AddonBits'
import AddonMenu from '../components/addons/AddonMenu'
import PinLimitSheet from '../components/addons/PinLimitSheet'
import { useAddonPins } from '../hooks/useAddonPins'
import AddonSettings from '../components/addons/AddonSettings'
import ApproveUpgradeDialog, { WaitingBanner } from '../components/addons/ApproveUpgradeDialog'
import MoveSourceDialog from '../components/addons/MoveSourceDialog'
import { OperatorFacts } from '../components/addons/OperatorFacts'
import { UpgradeConfirm } from '../components/addons/UpgradeControls'
import { addedByAddon, appActions, attentionOf, canRetry, formatBytes, localizedText, localizeRecord } from '../components/addons/addonState'
import { describeError, describeOutcome } from '../components/addons/errors'
import { isLocalFile } from '../components/addons/fileInstall'
import { pendingApprovals } from '../components/addons/hostGrantsState'
import { updateView, upgradeAvailability } from '../components/addons/updateState'
import { useAddonActions } from '../components/addons/useAddonActions'
import { useAddonUpgrade } from '../components/addons/useAddonUpgrade'
import { useAppsList } from '../components/addons/useAppsList'
import { useHostGrants } from '../components/addons/useHostGrants'
import OverviewTab from '../components/addons/page/OverviewTab'
import PermissionsTab from '../components/addons/page/PermissionsTab'
import SaveBar from '../components/addons/page/SaveBar'
import SetupTab, { SetupError } from '../components/addons/page/SetupTab'
import SummaryRail from '../components/addons/page/SummaryRail'
import AgentTools from '../components/addons/page/AgentTools'
import { useDelegation } from '../components/addons/page/useDelegation'
import { usePlaces } from '../components/places/usePlaces'
import { canPlace } from '../components/places/canPlace'
import { savedChannels, withChannelNames } from '../components/places/placesModel'
import { changeWords } from '../components/addons/page/words'
import '../components/addons/addons.css'
import '../components/addons/page/addonpage.css'

// The page of one installed add-on, /app/addons/<id>. The tabs are in ?tab=:
// Overview, Your setup (what this person lets it use), What it may do, and for
// administrators Settings and Updates and data. Hiding a tab is a convenience:
// the server checks the caller again on every call.
export default function AddonPage() {
  const { t } = useTranslation(['addons', 'upgrade'])
  const { addonId } = useParams()
  const { state, actor, canList, reloadRef, retry } = useAppsList(addonsApi)
  const app = state.apps.find(a => a.id === addonId) || null
  // An add-on that was listed and is gone was removed: back to the list.
  const seen = useRef('')
  if (app) seen.current = app.id
  const location = useLocation()

  // A link from an add-on to another one's bare address goes to that add-on's
  // own page, as it did before this page was here.
  if (app?.mainPage && location.state?.addonEntry) {
    const { from, fromLabel } = location.state
    return <Navigate to={app.mainPage} replace state={from ? { from, fromLabel } : undefined} />
  }
  if (app) return <Found key={`${actor}:${app.id}`} app={app} actor={actor} reloadRef={reloadRef} stale={state.stale} />
  let body
  if (state.status === 'loading') body = <PageLoading label={t('apps.loading')} />
  else if (state.status === 'error' || state.stale) {
    body = (
      <LoadError title={t('apps.loadError.title')} testId="addons-load-error" nothingChanged={false} onRetry={retry}>
        {describeError(state.error || { kind: 'busy' }, t)}
      </LoadError>
    )
  } else if (seen.current === addonId) {
    body = <EmptyState variant="no-results" title={t('page.removed')} actions={<Button size="sm" to="/app/addons">{t('page.back')}</Button>} />
  } else {
    body = (
      <EmptyState
        variant="unavailable"
        title={t('installed.missing', { id: addonId })}
        actions={<Button size="sm" to="/app/addons">{t('page.back')}</Button>}
      />
    )
  }
  return (
    <Page className="ao-addon" data-testid="addon-detail-missing">
      <Crumbs />
      {canList && body}
    </Page>
  )
}

function Crumbs() {
  const { t } = useTranslation('addons')
  return (
    <nav className="ao-crumbs" aria-label={t('page.crumbs')}>
      <Link to="/app/addons">{t('title')}</Link>
      <Icon name="chevron-right" aria-hidden="true" />
    </nav>
  )
}

function Found({ app, actor, reloadRef, stale }) {
  const { t, i18n } = useTranslation(['addons', 'upgrade'])
  const { features } = useHubAuth()
  const { t: adminText } = useTranslation('admin')
  const { isAdmin, hasFeature } = useAuth()
  const navigate = useNavigate()
  const { addToast } = useOutletContext() || {}
  const [params, setParams] = useSearchParams()
  const api = addonsApi
  const id = app.id
  const title = localizedText(app, 'title', i18n.language) || id

  const [record, setRecord] = useState(null)
  const [installedReload, setInstalledReload] = useState(0)
  useEffect(() => {
    if (!isAdmin) return undefined
    const ctl = new AbortController()
    api.installed(ctl.signal)
      .then(all => { if (!ctl.signal.aborted) setRecord(all.find(a => a.id === id) || null) })
      .catch(() => { /* the facts say the source is not known */ })
    return () => ctl.abort()
  }, [api, isAdmin, id, app.generation, app.update, installedReload, actor])
  const source = useMemo(() => (record ? localizeRecord(record, i18n.language) : null), [record, i18n.language])

  const reread = useCallback(() => { reloadRef.current(); setInstalledReload(n => n + 1) }, [reloadRef])
  const actions = useAddonActions(api, { onSettled: reread, adapter: addonsCatalog })
  const grants = useHostGrants({ enabled: Boolean(isAdmin) })
  const upgrade = useAddonUpgrade(api, { onChanged: reread })
  const ended = upgrade.records.length
  const grantsRef = useRef(grants)
  grantsRef.current = grants
  useEffect(() => {
    if (ended === 0) return
    reread()
    grantsRef.current?.reload?.()
  }, [ended, reread])

  const toastRef = useRef(addToast)
  toastRef.current = addToast
  const registry = useAddonRegistry()
  const setup = useDelegation(app, {
    revision: registry?.setupRevision || 0,
    onSaved: ({ changes, view, undo }) => {
      const what = changes.map(c => changeWords(c, view, t, i18n.language)).join('; ')
      toastRef.current?.(
        [t('delegation.saved'), what.charAt(0).toLocaleUpperCase() + what.slice(1)].filter(Boolean).join(' '),
        'success', undefined, { testId: 'delegation-saved', ...(undo ? { action: { label: t('setup.undo'), onClick: undo } } : {}) },
      )
    },
    onUndone: () => toastRef.current?.(t('setup.undone'), 'success', undefined, { testId: 'delegation-undone' }),
  })
  const placing = canPlace(setup.view)
  const placeData = usePlaces(id, { enabled: placing })
  const places = placing ? placeData : null
  // A saved channel that was confirmed as a place no longer needs anything.
  const items = useMemo(() => attentionItems(setup.view, setup.choices, setup.asks).filter(item => item.kind !== 'channelGone'
    || savedChannels(places?.data, setup.view.bindings.find(b => b.id === item.id)?.channels, item.id, storedConnections(setup.view).find(c => c.binding === item.id)?.channels).some(c => c.paused))
    // With places, a paused channel is a row of the places list.
    .map(item => (item.kind === 'channelGone' && places?.data ? { ...item, kind: 'channelPaused' } : item)),
  [setup.view, setup.choices, setup.asks, places?.data])
  const status = setupStatus(setup.view, items)
  // What is drawn names a saved channel by its chat, where LocalAI knows it.
  const shownSetup = places?.data ? { ...setup, view: withChannelNames(setup.view, places.data) } : setup

  const conns = useAddonConnections({ enabled: hasFeature('chats') })
  const hasSettings = Boolean(isAdmin && hasAddonSettings(app))
  const available = ADDON_TABS.filter(tab => (
    tab === 'overview' ? true
      : tab === 'setup' ? setup.anyAsk
        : tab === 'permissions' ? setup.anyAsk || isAdmin
          : tab === 'settings' ? hasSettings
            : Boolean(isAdmin && source)
  ))
  // The installed record arrives after the page: a link to Updates waits for it.
  const requested = params.get('tab') || 'overview'
  const tab = requested === 'updates' && isAdmin && !source ? 'updates' : resolveAddonTab(requested, available)
  const picking = tab === 'setup' ? params.get('tools') || '' : ''
  const go = useCallback((next, extra = {}, replace = false) => setParams(() => {
    const out = new URLSearchParams()
    if (next !== 'overview') out.set('tab', next)
    for (const [k, v] of Object.entries(extra)) out.set(k, v)
    return out
  }, { replace }), [setParams])
  const openTools = (agent) => go('setup', { tools: agent })
  const openSection = (section) => {
    go('setup')
    requestAnimationFrame(() => {
      const el = document.getElementById(`ao-section-${section}`)
      if (el?.tagName === 'DETAILS') el.open = true
      el?.scrollIntoView({ block: 'start' })
    })
  }
  const openPanel = (role = '') => registry?.openSetup(app, role)
  // ?setup=1[&role=] asks for the setup panel, once.
  const asked = params.get('setup') === '1'
  const openPanelRef = useRef(openPanel)
  openPanelRef.current = openPanel
  useEffect(() => {
    if (!asked) return
    const role = params.get('role') || ''
    openPanelRef.current(validSetupRole(role) ? role : '')
    go('setup', {}, true)
    // Only the request itself: the role is read with it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [asked, go])
  // The person has seen the way to their setup: the prompt after an install
  // has done its work.
  useEffect(() => { if (tab === 'setup') forgetSetupPrompt(id) }, [tab, id])

  // The Settings form keeps its edits while another tab shows.
  const [settingsSeen, setSettingsSeen] = useState(false)
  useEffect(() => { if (tab === 'settings') setSettingsSeen(true) }, [tab])
  const formGuards = settingsSeen && hasSettings && controlsOf(app).length > 0

  const pins = useAddonPins()

  const [removing, setRemoving] = useState(false)
  const [approving, setApproving] = useState(null)
  const [moving, setMoving] = useState(null)
  const remove = () => actions.run(`uninstall:${id}:${app.generation}`, {
    addonId: id,
    submit: (operationId, signal) => addonsCatalog.submitLifecycle({ operationId, action: 'uninstall', addonId: id, generation: 0 }, signal),
    verify: async (signal) => !(await api.installed(signal)).some(a => a.id === id),
  })
  const removal = actions.state[`uninstall:${id}:${app.generation}`]
  useEffect(() => { if (removal?.outcome === 'completed') navigate('/app/addons') }, [removal?.outcome, navigate])
  const canRemove = isAdmin && !app.admin?.required

  const update = isAdmin && source ? updateView(source.update) : null
  const approval = isAdmin && grants.data ? pendingApprovals(grants.data).find(a => a.id === id) : null
  const description = localizedText(app, 'description', i18n.language)
  const control = appActions(app)
  const startKey = `start:${id}:${app.generation}`
  const stopKey = `stop:${id}:${app.generation}`
  const startStop = (verb) => actions.run(`${verb}:${id}:${app.generation}`, {
    addonId: id,
    submit: (operationId, signal) => api.apps[verb](id, { operationId, generation: app.generation }, signal),
    // A completed status is not proof for this click: the owner answers a
    // replayed operation with its old status and applies nothing.
    verify: async (signal) => {
      const now = (await api.apps.list(signal)).find(a => a.id === id)
      return Boolean(now) && now.enabled === (verb === 'start')
    },
  })
  const working = actions.state[startKey]?.phase === 'working' || actions.state[stopKey]?.phase === 'working'
  const locked = working || Boolean(actions.unknown[id])

  const tabs = available.map(key => ({
    id: key,
    label: t(`page.tab.${key}`),
    ...(key === 'setup' && items.length ? { count: items.length, countTone: 'warn', countLabel: t('setup.needs.title', { count: items.length }), countTestId: 'setup-needs-count' } : {}),
  }))
  const rail = tab === 'overview' || (tab === 'setup' && !picking)

  return (
    <Page className="ao-addon ao-detail" data-testid="addon-detail" data-app={id}>
      <Crumbs />
      <header className="ao-addon__head">
        <AppIcon src={app.icon ? apiUrl(app.icon) : ''} id={id} name={title} size={48} />
        <div className="ao-addon__id">
          <div className="ao-addon__title">
            <h1 className="page-title">{title}</h1>
            <StateChip app={app} />
            {(app.update === 'update-pending' || update?.state === 'update-available') && <UpdateChip version={update?.state === 'update-available' ? update.version : ''} />}
            {items.length > 0 && <StatusChip tone="warn" label={t('setup.needs.chip', { count: items.length })} testId="setup-needs-chip" />}
          </div>
          <p className="ao-addon__meta">
            {description && <span className="ao-addon__lead">{description}</span>}
            <VersionText version={app.version} />
            {source?.sourceId && <span>{isLocalFile(source.sourceId) ? t('file.sourceValue') : t('meta.library', { library: source.sourceId })}</span>}
          </p>
        </div>
        <div className="ao-addon__acts">
          {app.mainPage && <Button variant="primary" icon="external-link" to={app.mainPage} data-testid="addon-open">{t('card.openNamed', { name: title })}</Button>}
          {control.start && <Button variant={app.mainPage ? 'secondary' : 'primary'} icon="toggle-on" busy={working} disabled={locked} onClick={() => startStop('start')}>{t('apps.start')}</Button>}
          {control.stop && <Button icon="pause" busy={working} disabled={locked} onClick={() => startStop('stop')}>{t('apps.stop')}</Button>}
          <AddonMenu name={title} {...pins.menuProps(id)} onRemove={canRemove ? () => setRemoving(true) : undefined} />
        </div>
      </header>

      {stale && <Callout tone="warn" testId="addons-stale">{t('apps.stale')}</Callout>}
      <Notices app={app} title={title} isAdmin={isAdmin} source={source} update={update} upgrade={upgrade} actions={actions} startKey={startKey} stopKey={stopKey} working={working} locked={locked} onRetry={canRetry(app) ? () => startStop('start') : null} onMove={setMoving} />
      {removal && removal.outcome && removal.outcome !== 'completed' && !actions.unknown[id] && <Callout tone="error" role="alert" testId="remove-error">{describeOutcome(removal.outcome, t, removal.error)}</Callout>}
      {approval && <WaitingBanner addon={approval} busy={Boolean(actions.unknown[id])} op={upgrade.opOf(id)} upgrade={upgrade} onReview={() => setApproving(approval)} />}

      <Tabs
        label={t('settingsTab.tabsLabel', { name: title })}
        idPrefix="ao-addon"
        panelId="ao-addon-panel"
        value={tab}
        onChange={(next) => go(next)}
        itemTestId="addon-detail-tab-"
        items={tabs}
      />

      <div role="tabpanel" id="ao-addon-panel" aria-labelledby={`ao-addon-tab-${tab}`} className="ao-addon__body" data-rail={rail ? 'true' : undefined} data-tab={tab}>
        <div className="ao-addon__main">
          {tab === 'overview' && (
            <OverviewTab app={app} language={i18n.language} isAdmin={isAdmin} setup={setup} state={status} links={navigationItems([app], { language: i18n.language })}
              connections={conns.byAddon[id] || []} agents={conns.agents} kinds={conns.kinds || []} onSetup={() => go('setup')} />
          )}
          {tab === 'setup' && !picking && <SetupTab app={app} title={title} setup={shownSetup} items={items} onTools={openTools} onSection={openSection} onNavigate={navigate} onPanel={openPanel} places={places} />}
          {picking && (
            <>
              <SetupError setup={setup} />
              <AgentTools key={picking} app={app} title={title} setup={setup} agent={picking} onBack={() => go('setup')} />
            </>
          )}
          {tab === 'setup' && <SaveBar setup={setup} />}
          {tab === 'permissions' && <PermissionsTab app={app} setup={setup} grants={grants} isAdmin={isAdmin} onSetup={() => go('setup')} />}
          {hasSettings && (tab === 'settings' || formGuards) && (
            <div hidden={tab !== 'settings'}>
              <p className="ao-admin-only"><Icon name="lock" aria-hidden="true" /> {t('page.adminOnly')}</p>
              <AddonSettings app={app} title={title} extraDirty={setup.dirty} />
            </div>
          )}
          {tab === 'updates' && (source
            ? (
              <div className="ao-updates">
                <p className="ao-admin-only"><Icon name="lock" aria-hidden="true" /> {t('page.adminOnly')}</p>
                {isAdmin && features[FEATURE_REPLICATION] && (
                  <Button variant="secondary" to={'/app/settings?group=replication&addon=' + encodeURIComponent(id)}>{adminText('replication.group.label')}</Button>
                )}
                <OperatorFacts
                  addon={source}
                  api={api}
                  language={i18n.language}
                  actions={actions}
                  check={upgrade.checks[id]}
                  upgraded={upgrade.records.some(r => r.outcome === 'completed' && r.addonId === id)}
                  upgradeOp={upgrade.opOf(id)}
                  onCheck={() => upgrade.check(source)}
                  onUpgrade={() => upgrade.ask(source)}
                />
                {canRemove && (
                  <div><Button variant="danger-ghost" icon="trash" disabled={locked} onClick={() => setRemoving(true)} data-testid="pane-remove">{t('card.removeNamed', { name: title })}</Button></div>
                )}
              </div>
            )
            : <PageLoading label={t('apps.loading')} />)}
        </div>
        {rail && (
          <aside className="ao-addon__rail">
            {setup.anyAsk && <SummaryRail app={app} setup={shownSetup} state={status} places={places} />}
            {tab === 'overview' && <About app={app} isAdmin={isAdmin} source={source} />}
          </aside>
        )}
      </div>

      {!formGuards && <UnsavedChangesGuard when={setup.dirty} />}
      <ConfirmDialog
        open={removing}
        danger
        title={t('card.removeTitle', { name: title })}
        message={<p>{t('card.removeBody', { name: title })}</p>}
        confirmLabel={t('card.remove')}
        onConfirm={() => { setRemoving(false); remove() }}
        onCancel={() => setRemoving(false)}
      />
      <UpgradeConfirm upgrade={upgrade} />
      {moving && source && (
        <MoveSourceDialog
          addon={source}
          title={title}
          target={moving}
          actions={actions}
          api={api}
          onClose={() => setMoving(null)}
          onDone={() => {
            setMoving(null)
            grants.reload()
            reread()
            toastRef.current?.(t('move.done', { name: title, library: moving.sourceName }), 'success')
          }}
        />
      )}
      {approving && (
        <ApproveUpgradeDialog
          addon={approving}
          sourceId={source?.sourceId}
          upgrade={upgrade}
          onClose={() => setApproving(null)}
          onDone={() => { setApproving(null); grants.reload(); reread() }}
        />
      )}
      <PinLimitSheet limit={pins.limit} onClose={pins.closeLimit} />
    </Page>
  )
}

function About({ app, isAdmin, source }) {
  const { t } = useTranslation('addons')
  return (
    <section className="ao-box" aria-labelledby="ao-about">
      <h3 id="ao-about" className="ao-box__title">{t('page.about')}</h3>
      <dl className="dk-kv ao-kv ao-about" data-testid="preview-facts">
        <dt>{t('preview.version')}</dt><dd>{app.version}</dd>
        {isAdmin && <><dt>{t('trust.library')}</dt><dd data-testid="preview-source">{source ? `${source.sourceId || '—'}${source.channel ? ` · ${source.channel}` : ''}` : t('preview.sourceUnknown')}</dd></>}
        <dt>{t('preview.id')}</dt><dd className="dk-mono">{app.id}</dd>
        {source?.storage && <><dt>{t('manage.data')}</dt><dd>{formatBytes(source.storage.bytes)}</dd></>}
      </dl>
    </section>
  )
}

// A refused or failed turn on. The reason is the server's own words. An add-on
// whose package this server cannot run (installed_incompatible) says so, and
// offers the upgrade when a version that fits is listed; with none listed it
// says there is nothing to do but keep it off or remove it.
const INSTALLED_INCOMPATIBLE = 'installed_incompatible'

function EnableFailed({ title, outcome, reason, fix }) {
  const { t } = useTranslation('addons')
  const incompatible = outcome.error && outcome.error.type === INSTALLED_INCOMPATIBLE
  return (
    <Notice
      severity="error"
      title={t(incompatible ? 'notice.incompatibleTitle' : 'notice.enableFailedTitle', { name: title })}
      reason={reason}
      who={incompatible && !fix ? t('notice.noUpgrade') : undefined}
      fix={fix}
      testId="pane-enable-failed"
      data-cause={incompatible ? INSTALLED_INCOMPATIBLE : undefined}
    />
  )
}

// What needs a decision now, whatever tab shows: a failure, an update, an
// action that did not go through.
function Notices({ app, title, isAdmin, source, update, upgrade, actions, startKey, stopKey, working, locked, onRetry, onMove }) {
  const { t } = useTranslation('addons')
  const added = addedByAddon(app)
  const pending = Boolean(actions.unknown[app.id])
  const result = actions.state[startKey]?.phase !== 'working' ? actions.state[startKey] : null
  const stopResult = actions.state[stopKey]?.phase !== 'working' ? actions.state[stopKey] : null
  const outcome = result || stopResult
  const attention = attentionOf(app, source)
  const restarts = Number(source?.restarts) || 0
  const canUpgrade = Boolean(upgrade && source && update?.state === 'update-available' && upgradeAvailability(source, { isAdmin, pending: true }).startable)
  const upgrading = Boolean(source) && upgrade.working(app.id)
  // The turn-on failure of an incompatible package carries the Upgrade button, so the plain update notice steps aside.
  const incompatibleShown = !pending && result?.error?.type === INSTALLED_INCOMPATIBLE && Boolean(result.outcome)
  return (
    <>
      {attention === 'failed' && (
        <Callout tone="error" title={t('attention.failedTitle', { name: title })} testId="pane-failed"
          actions={onRetry && <Button size="sm" icon="refresh" busy={working} disabled={locked} onClick={onRetry} data-testid="pane-retry">{t('attention.retry')}</Button>}>
          {restarts > 0 ? t('attention.failedRestarts', { count: restarts }) : t('attention.failedOnce')}{' '}
          {added.tools > 0 ? t('attention.toolsOff', { count: added.tools }) : added.page ? t('attention.pageOff') : ''}
        </Callout>
      )}
      {canUpgrade && !incompatibleShown && (
        <Notice
          severity="warn"
          icon="arrow-up"
          title={t('preview.updateTitle', { version: update.version })}
          reason={t('attention.updateBody', { current: source.version })}
          testId="pane-update"
          fix={{ label: t('updates.upgrade'), onClick: () => upgrade.ask(source), busy: upgrading, disabled: upgrading || pending, ariaLabel: t('updates.upgradeNamed', { name: title }) }}
        />
      )}
      {isAdmin && (source?.moveTargets || []).map(target => (
        <Notice
          key={target.sourceId}
          severity="info"
          title={t('move.noticeTitle', { library: target.sourceName })}
          reason={t('move.noticeBody', { library: target.sourceName })}
          testId="pane-move"
          data-library={target.sourceId}
          fix={{ label: t('move.action'), onClick: () => onMove(target), disabled: pending, ariaLabel: t('move.actionNamed', { name: title, library: target.sourceName }) }}
        />
      ))}
      {isAdmin && app.admin?.required && <Callout tone="info" testId="pane-required">{t('required.note')}</Callout>}
      {working && <p className="ao-card__note" role="status">{t('apps.working')}</p>}
      {pending
        ? <UnknownNotice addonId={app.id} actions={actions} className="ao-card__note" />
        : outcome && outcome.outcome && describeOutcome(outcome.outcome, t, outcome.error) && (
          outcome === result
            ? (
              <EnableFailed
                title={title}
                outcome={outcome}
                reason={describeOutcome(outcome.outcome, t, outcome.error)}
                fix={canUpgrade ? { label: t('updates.upgrade'), onClick: () => upgrade.ask(source), busy: upgrading, disabled: upgrading, ariaLabel: t('updates.upgradeNamed', { name: title }) } : null}
              />
            )
            : <Callout tone="error" role="alert">{describeOutcome(outcome.outcome, t, outcome.error)}</Callout>
        )}
    </>
  )
}
