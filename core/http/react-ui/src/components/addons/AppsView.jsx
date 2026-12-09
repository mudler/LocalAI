/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, LoadError, Notice, SearchField, Segmented, SkeletonRows, TabPanel, Tabs } from '../ui'
import { addonHref } from '../../utils/addonSettings'
import { useAppsList } from './useAppsList'
import SetupPrompt from './SetupPrompt'
import { useAuth } from '../../context/AuthContext'
import SideSheet from '../SideSheet'
import AddonSlot from '../../addons/AddonSlot'
import { useHubAuth } from '../hub/useHubAuth'
import AddonRow from './AddonRow'
import AddonTable from './AddonTable'
import AttentionStrip from './AttentionStrip'
import BulkBar from './BulkBar'
import { VIEWS, VIEW_KEY, bulkTargets, nextSort, sortRows } from './addonTable'
import { useBulkRun } from './useBulkRun'
import { useStoredChoice } from '../../hooks/useStoredChoice'
import { useNarrow } from '../../hooks/useNarrow'
import { upgradeFailureWords } from './updateReview'
import { apiUrl } from '../../utils/basePath'
import ConfirmDialog from '../ConfirmDialog'
import { useNavigation } from '../../context/NavigationContext'
import { buildTiles, filterTiles, resolvePins } from '../../utils/addonTiles'
import { useAddonConnections } from '../../hooks/useAddonConnections'
import { rowState } from '../../utils/chatConnectors'
import { AppIcon, UnknownNotice } from './AddonBits'
import { AddonUpgradeAction, UpgradeConfirm } from './UpgradeControls'
import { useAddonUpgrade } from './useAddonUpgrade'
import { updateView, upgradeAvailability } from './updateState'
import FirstRun, { PagesHint } from './FirstRun'
import { attentionOf, fileOperation, filterByState, groupTiles, listState, localizedText, localizeRecord, sortByAttention, staleKind, STATE_FILTERS, upgradingTitles } from './addonState'
import { describeError, describeOutcome } from './errors'
import ApproveUpgradeDialog, { WaitingBanner } from './ApproveUpgradeDialog'
import AddonOpStatus from './AddonOpStatus'
import { approvalStage, pendingApprovals } from './hostGrantsState'
import { useAddonActions } from './useAddonActions'

const NO_RECORDS = {}

// The installed add-ons as a list. The owner decides what is listed; this view
// only draws it, and a row opens the page of its add-on. Start and stop are
// offered to administrators and the server refuses everyone else whatever this
// view shows.
export default function AppsView({ api, adapter, onSummary, grants, queue, fileOp = null }) {
  const { t, i18n } = useTranslation('addons')
  const { hasFeature, isAdmin } = useAuth()
  const { state, actor, scope, canList, reloadRef, retry } = useAppsList(api)

  // The installed record of an add-on, for the administrator's Details in the
  // pane. A change reads it again.
  const [installedRecords, setInstalledInfo] = useState({})
  const installedRaw = installedRecords.actor === actor ? installedRecords.value : NO_RECORDS
  // The records name an add-on in dialogs and cards: in the user's language.
  const installedInfo = useMemo(() => (installedRaw === NO_RECORDS ? NO_RECORDS : Object.fromEntries(Object.entries(installedRaw).map(([id, rec]) => [id, localizeRecord(rec, i18n.language)]))), [installedRaw, i18n.language])
  const [installedReload, setInstalledReload] = useState(0)
  const actions = useAddonActions(api, {
    onSettled: () => {
      reloadRef.current()
      setInstalledReload(n => n + 1)
    },
    adapter,
  })
  const startStop = useCallback((app, verb) => {
    return actions.run(`${verb}:${app.id}:${app.generation}`, {
      addonId: app.id,
      submit: (operationId, signal) => api.apps[verb](app.id, { operationId, generation: app.generation }, signal),
      // A completed status is not proof for this click: the owner answers a
      // replayed operation with its old status and applies nothing.
      verify: async (signal) => {
        const now = (await api.apps.list(signal)).find(a => a.id === app.id)
        return Boolean(now) && now.enabled === (verb === 'start')
      },
    })
  }, [actions, api])

  // Remove is the typed uninstall action: the data is kept, so installing the
  // add-on again picks it up. The owner refuses anyone but an administrator.
  const [removing, setRemoving] = useState(null)
  const [approving, setApproving] = useState(null)
  const remove = useCallback((tile) => {
    return actions.run(`uninstall:${tile.id}:${tile.app.generation}`, {
      addonId: tile.id,
      submit: (operationId, signal) => adapter.submitLifecycle({ operationId, action: 'uninstall', addonId: tile.id, generation: 0 }, signal),
      verify: async (signal) => !(await api.installed(signal)).some(a => a.id === tile.id),
    })
  }, [actions, adapter, api])

  const upgrade = useAddonUpgrade(api, { onChanged: () => { setInstalledReload(n => n + 1); reloadRef.current() } })
  // An upgrade runs in the upgrade store and may end after this page was left
  // and opened again, or from Activity: the lists are read again whenever one
  // ends.
  const endedCount = upgrade.records.length
  const grantsRef = useRef(grants)
  grantsRef.current = grants
  useEffect(() => {
    if (endedCount === 0) return
    reloadRef.current()
    setInstalledReload(n => n + 1)
    // An approved upgrade that ended also settles the approval the page lists.
    grantsRef.current?.reload?.()
  }, [endedCount, reloadRef])
  const installedList = useMemo(() => Object.values(installedInfo), [installedInfo])
  // A bulk run reads each add-on as it is when its turn comes, not as it was
  // when the run began.
  const installedRef = useRef(installedInfo)
  installedRef.current = installedInfo

  const nav = useNavigation()
  // Under the legacy switch the Build hub row draws the app.nav slot instead.
  const legacy = useHubAuth().features.addon_navigation === false
  const [query, setQuery] = useState('')
  const [stateFilter, setStateFilter] = useState('all')
  const [limit, setLimit] = useState(false)
  // The list or the table, kept per browser. A phone always gets the list.
  const [layout, setLayout] = useStoredChoice(VIEW_KEY, 'list', VIEWS)
  const narrow = useNarrow()
  const shownLayout = narrow ? 'list' : layout
  const [sort, setSort] = useState(null)
  const [selected, setSelected] = useState(() => new Set())
  const [bulkRemoving, setBulkRemoving] = useState(false)
  const bulk = useBulkRun()
  const navigate = useNavigate()
  const { t: tn } = useTranslation('nav')
  // The messaging connections, for the groups, the setup strip and the details.
  const conns = useAddonConnections({ enabled: canList && hasFeature('chats') })

  const tiles = useMemo(() => buildTiles(state.apps, nav.builtin, { language: i18n.language }), [state.apps, nav.builtin, i18n.language])
  const tilesRef = useRef(tiles)
  tilesRef.current = tiles
  const titleOf = useCallback((tile) => (tile.titleKey ? tn(tile.titleKey) : tile.title), [tn])
  const pinOrder = useMemo(() => resolvePins(nav.pinIds, tiles).map(x => x.id), [nav.pinIds, tiles])
  const pinnedIds = useMemo(() => new Set(pinOrder), [pinOrder])
  // Pinned apps come first, in pin order; the rest keep the catalog order.
  const shown = useMemo(() => {
    const found = filterTiles(tiles, query, titleOf)
    const rank = new Map(pinOrder.map((id, i) => [id, i]))
    return [...found.filter(x => rank.has(x.id)).sort((a, b) => rank.get(a.id) - rank.get(b.id)), ...found.filter(x => !rank.has(x.id))]
  }, [tiles, query, titleOf, pinOrder])
  // What needs a person goes first (failed, update, starting); the filter
  // narrows the rows but never the attention callouts above them.
  const rows = useMemo(() => filterByState(sortByAttention(shown, installedInfo), stateFilter), [shown, installedInfo, stateFilter])

  // The installed records, for the administrator: Details and the upgrade
  // action on the list both read them. A change of any add-on (generation,
  // notice) reads them again.
  const appsKey = state.apps.map(a => `${a.id}:${a.generation}:${a.update || ''}`).join('|')
  useEffect(() => {
    if (!isAdmin || !canList || !appsKey) return undefined
    const ctl = new AbortController()
    const current = () => scope.current === actor && !ctl.signal.aborted
    api.installed(ctl.signal)
      .then(list => { if (current()) setInstalledInfo({ actor, value: Object.fromEntries(list.map(a => [a.id, a])) }) })
      .catch(() => { /* a row says nothing about its source */ })
    return () => ctl.abort()
  }, [api, isAdmin, canList, appsKey, installedReload, actor, scope])

  const firstRunNow = state.status === 'ready' && !state.stale && listState({ apps: state.apps, shownCount: tiles.length, query: '', isAdmin, canList }) === 'first-run'
  useEffect(() => {
    if (!onSummary) return
    onSummary(state.status === 'ready' ? { count: tiles.length, firstRun: firstRunNow } : null)
  }, [onSummary, state.status, tiles.length, firstRunNow])

  // What needs a person, for the one strip over the list: an add-on that failed
  // and an add-on with a connection that cannot answer yet (no token, or its
  // add-on does not run). An update is not setup: it is the action of its row.
  const attention = useMemo(() => {
    const failed = []
    const setup = []
    for (const tile of tiles) {
      if (!tile.app) continue
      if (attentionOf(tile.app, installedInfo[tile.id]) === 'failed') { failed.push(tile); continue }
      const broken = (conns.byAddon[tile.id] || []).filter(c => rowState(c) === 'attention')
      if (broken.length > 0) setup.push({ tile, connections: broken })
    }
    return { failed, setup }
  }, [tiles, installedInfo, conns.byAddon])
  const setupIds = useMemo(() => new Set(attention.setup.map(x => x.tile.id)), [attention.setup])

  const onPin = async (id) => {
    if (pinnedIds.has(id)) { await nav.unpin(id); return }
    const result = await nav.pin(id)
    if (result.needsUnpin) setLimit(true)
  }
  // A built-in has a page of its own and nothing to manage.
  const openDetail = (id) => {
    const tile = tiles.find(x => x.id === id)
    navigate(tile && !tile.app ? tile.target : addonHref(id))
  }

  if (state.status === 'loading') {
    return <SkeletonRows count={3} label={t('apps.loading')} className="ao-skeleton" />
  }
  // An error, or a stale copy of an empty list, is never the empty state: the
  // page only says "no add-ons" when the owner answered with an empty list.
  if (state.status === 'error' || (state.stale && state.apps.length === 0)) {
    const loadError = state.error || { kind: 'busy' }
    const kind = loadError.kind
    return (
      <LoadError
        title={t('apps.loadError.title')}
        testId="addons-load-error"
        nothingChanged={false}
        onRetry={retry}
      >
        {[
          describeError(loadError, t),
          kind !== 'auth' && kind !== 'denied' && kind !== 'invalid' ? t('apps.loadError.paused') : '',
          t('common:ui.loadError.nothingChanged'),
        ].filter(Boolean).join(' ')}
      </LoadError>
    )
  }

  const view = listState({ apps: state.apps, shownCount: shown.length, query, isAdmin, canList })
  const firstRun = view === 'first-run'
  // Upgrades held for host access: the old version runs on, and the
  // administrator approves what the new one asks for. The plain Upgrade of
  // such an add-on would be refused, so only the approval offers it. An
  // approval nobody has acted on is one line of the strip; one that is queued,
  // running, being canceled or failed keeps its own banner, which says how it
  // goes and offers Cancel or a new review.
  const approvals = isAdmin && grants && grants.data ? pendingApprovals(grants.data) : []
  const waitingIds = new Set(approvals.map(a => a.id))
  const decide = approvals.filter(a => approvalStage(upgrade.opOf(a.id)) === 'waiting')
  const banners = approvals.filter(a => approvalStage(upgrade.opOf(a.id)) !== 'waiting')
  const tileOf = (id) => tiles.find(x => x.id === id)
  const strip = firstRun ? [] : [
    ...attention.failed.map(tile => {
      const restarts = Number(installedInfo[tile.id]?.restarts) || 0
      return {
        key: `failed:${tile.id}`, id: tile.id, icon: tile.icon, name: titleOf(tile), testId: 'attention-failed',
        sentence: t('attention.sumFailed', { name: titleOf(tile) }),
        detail: restarts > 0 ? t('attention.failedRestarts', { count: restarts }) : t('attention.failedOnce'),
        action: { label: t('card.review'), ariaLabel: t('card.reviewNamed', { name: titleOf(tile) }), onClick: () => openDetail(tile.id), testId: 'attention-fix' },
      }
    }),
    ...attention.setup.map(({ tile, connections }) => ({
      key: `setup:${tile.id}`, id: tile.id, icon: tile.icon, name: titleOf(tile), testId: 'attention-connection',
      sentence: t('attention.sumSetup', { name: titleOf(tile) }),
      detail: t('attention.connectionBody', { count: connections.length, reason: connections[0].reason || '' }),
      action: { label: t('card.setUp'), ariaLabel: t('card.setUpNamed', { name: titleOf(tile) }), onClick: () => openDetail(tile.id), primary: true, testId: 'attention-fix' },
    })),
    ...decide.map(a => ({
      key: `approval:${a.id}`, id: a.id, icon: tileOf(a.id)?.icon, name: a.title, testId: 'host-waiting', data: { 'data-stage': 'waiting' },
      sentence: t('hostAccess.waiting.title', { name: a.title, version: a.pendingUpgrade.version }),
      detail: t('hostAccess.waiting.body', { current: a.version, count: a.pendingUpgrade.delta.length }),
      action: { label: t('hostAccess.waiting.review'), ariaLabel: t('hostAccess.waiting.reviewNamed', { name: a.title }), onClick: () => setApproving(a), disabled: Boolean(actions.unknown[a.id]), primary: true, testId: 'host-waiting-review' },
    })),
  ]
  // Everything a row says, for the list, the table, the sort and the bulk bar.
  const describe = (tile) => {
    const rec = installedInfo[tile.id]
    const uv = isAdmin && rec ? updateView(rec.update) : null
    return {
      rec,
      attention: tile.app ? attentionOf(tile.app, rec) : '',
      needsSetup: setupIds.has(tile.id),
      waitingApproval: waitingIds.has(tile.id),
      updateVersion: uv && uv.state === 'update-available' ? uv.version : '',
    }
  }
  const updatesCount = tiles.filter(tile => tile.app && (tile.app.update === 'update-pending' || describe(tile).updateVersion)).length
  // The props of one row, the same for the list and the table.
  const rowProps = (tile) => {
    const facts = describe(tile)
    // An install from a file whose dialog was closed shows on its row like an upgrade does.
    const fileRow = isAdmin && tile.app && fileOp && fileOp.addonId === tile.id ? fileOp : null
    const op = isAdmin && tile.app ? (upgrade.opOf(tile.id) || (fileRow ? fileOperation(fileRow, tile.id) : null)) : null
    const note = isAdmin && tile.app && !op ? upgrade.noteOf(tile.id) : null
    return {
      tile,
      pinned: pinnedIds.has(tile.id),
      attention: facts.attention,
      needsSetup: facts.needsSetup,
      updateVersion: facts.updateVersion,
      waitingApproval: facts.waitingApproval,
      upgrading: op && op.state !== 'failed' ? op : null,
      operation: op || note ? <AddonOpStatus op={op} note={note} name={titleOf(tile)} version={tile.app.version} onCancel={upgrade.cancel} onDismiss={fileRow && !upgrade.opOf(tile.id) ? undefined : upgrade.dismiss} onDismissNote={upgrade.closeNote} /> : null,
      sourceId: facts.rec ? facts.rec.sourceId : '',
      onPin,
      onMove: nav.move,
      onOpenDetail: openDetail,
      onApprove: (id) => { const a = approvals.find(x => x.id === id); if (a) setApproving(a) },
      approveBusy: Boolean(actions.unknown[tile.id]),
      onRemove: isAdmin && !tile.app?.admin?.required ? setRemoving : undefined,
      upgradeInline: Boolean(tile.app) && upgradeAvailability(facts.rec, { isAdmin, pending: tile.app.update === 'update-pending' }).startable,
      upgrade: tile.app ? (
        <AddonUpgradeAction
          addon={facts.rec}
          pending={tile.app.update === 'update-pending'}
          isAdmin={isAdmin}
          upgrade={upgrade}
          variant="secondary"
          working={Boolean(actions.unknown[tile.id]) || upgrade.working(tile.id) || Boolean(tile.app.operation)}
        />
      ) : null,
    }
  }
  const tableRows = sortRows(rows, sort, { describe, titleOf, language: i18n.language })
  // What is selected is only what is still listed and shown: a removed add-on,
  // or one the filter hides, is not acted on.
  const selectedTiles = rows.filter(tile => tile.app && selected.has(tile.id))
  const targets = bulkTargets(selectedTiles, { isAdmin, describe })
  const toggleOne = (id) => setSelected(prev => { const next = new Set(prev); if (next.has(id)) next.delete(id); else next.add(id); return next })
  const toggleAll = (ids, on) => setSelected(prev => { const next = new Set(prev); for (const id of ids) { if (on) next.add(id); else next.delete(id) } return next })
  const resultOf = (r) => (r && r.outcome === 'completed' ? { ok: true } : { ok: false, message: r ? describeOutcome(r.outcome, t, r.error) : t('queue.noAnswer') })
  // One action over the selected add-ons, one after the other, reading each
  // add-on as it is when its turn comes. A refusal or a failure of one row is
  // its own result and does not stop the others.
  const runBulk = async (kind) => {
    const chosen = kind === 'update' ? targets.update : kind === 'on' ? targets.on : kind === 'off' ? targets.off : targets.remove
    const failed = new Set()
    await bulk.start(kind, chosen, async (tile) => {
      const now = tilesRef.current.find(x => x.id === tile.id) || tile
      let result
      if (kind === 'on' || kind === 'off') result = resultOf(await startStop(now.app, kind === 'on' ? 'start' : 'stop'))
      else if (kind === 'remove') result = resultOf(await remove(now))
      else {
        const out = await upgrade.upgrade(installedRef.current[tile.id])
        result = out && out.ok ? { ok: true } : { ok: false, message: out ? upgradeFailureWords(out.message, t) : t('queue.noAnswer') }
      }
      if (!result.ok) failed.add(tile.id)
      return result
    })
    // The rows that went through leave the selection; a failed row stays
    // selected, so it can be tried again.
    setSelected(prev => {
      const next = new Set(prev)
      for (const id of chosen.map(x => x.id)) if (!failed.has(id)) next.delete(id)
      return next
    })
  }
  const renderGroups = () => (
    <div className="ao-groups" aria-label={t('apps.listLabel')}>
      {groupTiles(rows, { connectorAddons: conns.addonIds }).map(group => (
        <section key={group.id} className="ao-group" data-testid="addon-group" data-group={group.id} aria-labelledby={`ao-group-${group.id}`}>
          <h2 className="ao-group__title" id={`ao-group-${group.id}`}>{t(`groups.${group.id}`)}</h2>
          <ul className="ao-tiles">
            {group.tiles.map(tile => <AddonRow key={tile.id} {...rowProps(tile)} />)}
          </ul>
        </section>
      ))}
    </div>
  )
  return (
    <div className="ao-apps">
      {state.stale && <StaleNotice state={state} onRetry={() => reloadRef.current()} />}
      <BlockedShares entries={state.blocked} />
      {Object.entries(actions.state).filter(([key, r]) => key.startsWith('uninstall:') && r.outcome && r.outcome !== 'completed' && !actions.unknown[key.split(':')[1]]).map(([key, r]) => (
        <Callout key={key} tone="error" role="alert" className="ao-callout" testId="remove-error">{describeOutcome(r.outcome, t, r.error)}</Callout>
      ))}
      {Object.keys(actions.unknown).filter(id => actions.unknown[id].key.startsWith('uninstall:')).map(id => (
        <UnknownNotice key={id} addonId={id} actions={actions} className="ao-card__note" />
      ))}
      <SetupPrompt apps={state.apps} />
      <div className="ao-split__list">
          <AttentionStrip items={strip} />
          {!firstRun && banners.length > 0 && (
            <div className="ao-attention-ops">
              {banners.map(a => <WaitingBanner key={a.id} addon={a} busy={Boolean(actions.unknown[a.id])} op={upgrade.opOf(a.id)} upgrade={upgrade} onReview={() => setApproving(a)} />)}
            </div>
          )}
          {!firstRun && (
            <div className="ao-toolbar">
              <SearchField value={query} onChange={setQuery} label={t('drawer.search')} testId="addon-search" />
              <Segmented
                options={STATE_FILTERS.map(id => ({ id, label: t(`filter.${id}`) }))}
                value={stateFilter}
                onChange={setStateFilter}
                label={t('filter.label')}
              />
              {isAdmin && installedList.length > 0 && (
                <Button size="sm" variant="ghost" icon="arrow-up" to="/app/updates" data-testid="addons-open-updates" aria-label={updatesCount > 0 ? t('updates.openCount', { count: updatesCount }) : undefined}>
                  {t('updates.open')}
                  {updatesCount > 0 && <span className="dk-badge dk-badge--count dk-badge--accent" data-testid="addons-updates-count">{updatesCount}</span>}
                </Button>
              )}
              {!narrow && (
                <Tabs
                  variant="pill"
                  className="ao-viewswitch"
                  label={t('view.label')}
                  idPrefix="av"
                  value={layout}
                  onChange={setLayout}
                  items={VIEWS.map(id => ({ id, label: t(`view.${id}`), testId: `addons-view-${id}` }))}
                />
              )}
            </div>
          )}
          {view === 'first-run' ? (
            <FirstRun adapter={adapter} queue={queue} />
          ) : view === 'no-match' ? (
            <EmptyState
              variant="no-results"
              title={t('apps.noMatchTitle')}
              body={t('apps.noMatchBody', { query: query.trim() })}
              actions={<Button size="sm" variant="ghost" onClick={() => setQuery('')}>{t('apps.clearSearch')}</Button>}
            />
          ) : view === 'none' ? (
            <>
              <EmptyState variant="unavailable" title={t('apps.emptyTitle')} body={t('apps.emptyBody')} />
              <PagesHint />
            </>
          ) : rows.length === 0 ? (
            <EmptyState
              variant="no-results"
              title={t(`filter.none.${stateFilter}`)}
              actions={<Button size="sm" variant="ghost" onClick={() => setStateFilter('all')}>{t('filter.showAll')}</Button>}
            />
          ) : (
            <>
              {(selectedTiles.length > 0 || bulk.run) && shownLayout === 'table' && (
                <BulkBar count={selectedTiles.length} targets={targets} run={bulk.run} onAct={(kind) => (kind === 'remove' ? setBulkRemoving(true) : runBulk(kind))} onClear={() => setSelected(new Set())} onCloseRun={bulk.dismiss} />
              )}
              {narrow ? (
                renderGroups()
              ) : (
                <TabPanel idPrefix="av" value={layout} flush>
                  {shownLayout === 'table' ? (
                    <AddonTable
                      rows={tableRows}
                      titleOf={titleOf}
                      describe={describe}
                      selected={selected}
                      onToggle={toggleOne}
                      onToggleAll={toggleAll}
                      sort={sort}
                      onSort={(key) => setSort(cur => nextSort(cur, key))}
                      bulk={bulk.run}
                      rowProps={rowProps}
                      onOpenDetail={openDetail}
                    />
                  ) : renderGroups()}
                </TabPanel>
              )}
            </>
          )}
      </div>
      {!legacy && <div className="ao-nav-slot"><AddonSlot slot="app.nav" context={null} /></div>}
      <ConfirmDialog
        open={Boolean(removing)}
        danger
        title={removing ? t('card.removeTitle', { name: titleOf(removing) }) : ''}
        message={removing ? <p>{t('card.removeBody', { name: removing.title })}</p> : null}
        confirmLabel={t('card.remove')}
        onConfirm={() => { const x = removing; setRemoving(null); remove(x) }}
        onCancel={() => setRemoving(null)}
      />
      <ConfirmDialog
        open={bulkRemoving}
        danger
        title={t('bulk.removeTitle', { count: targets.remove.length })}
        message={(
          <>
            <ul className="ao-bulk__names">{targets.remove.map(tile => <li key={tile.id}>{titleOf(tile)}</li>)}</ul>
            <p>{t('bulk.removeBody', { count: targets.remove.length })}</p>
          </>
        )}
        confirmLabel={t('bulk.removeConfirm', { count: targets.remove.length })}
        onConfirm={() => { setBulkRemoving(false); runBulk('remove') }}
        onCancel={() => setBulkRemoving(false)}
      />
      <UpgradeConfirm upgrade={upgrade} />
      {approving && (
        <ApproveUpgradeDialog
          addon={approving}
          sourceId={installedInfo[approving.id]?.sourceId}
          upgrade={upgrade}
          onClose={() => setApproving(null)}
          onDone={(done) => { setApproving(cur => (cur && cur.id === done.id ? null : cur)); grants?.reload(); reloadRef.current() }}
        />
      )}
      {limit && (
        <SideSheet title={t('drawer.limitTitle')} onClose={() => setLimit(false)} closeLabel={t('drawer.close')} testId="pin-limit">
          <p>{t('drawer.limitBody')}</p>
        </SideSheet>
      )}
    </div>
  )
}

// What other people shared with this person in add-ons they may not use: one
// row per add-on, so a share never just fails to show up. It names the people
// and counts the items, never an item.
function BlockedShares({ entries }) {
  const { t, i18n } = useTranslation('addons')
  if (!entries || entries.length === 0) return null
  const list = new Intl.ListFormat(i18n.language, { type: 'conjunction' })
  return (
    <ul className="ao-blocked" aria-label={t('blocked.label')} data-testid="addons-blocked-shares">
      {entries.map(entry => (
        <li key={entry.addonId} data-app={entry.addonId}>
          <Notice
            severity="info"
            title={localizedText(entry, 'title', i18n.language) || entry.addonId}
            reason={`${t('blocked.shared', {
              count: entry.count,
              owner: entry.owners?.length ? list.format(entry.owners) : t('blocked.someone'),
            })} ${t('blocked.fix')}`}
          />
        </li>
      ))}
    </ul>
  )
}

// The banner over a list that may be out of date. It says why, names the
// add-ons the owner is upgrading when the last list knew of it, and offers a
// retry now; the page also asks again by itself, slower after each failure.
function StaleNotice({ state, onRetry }) {
  const { t } = useTranslation('addons')
  const kind = staleKind(state)
  const names = upgradingTitles(state.apps)
  const title = kind === 'unreachable'
    ? t('apps.busy.unreachable')
    : names.length > 0 ? t('apps.busy.upgrading', { names: names.join(', ') }) : t('apps.busy.generic')
  return (
    <Notice
      severity="warn"
      title={title}
      reason={t('apps.busy.reason')}
      fix={{ label: t('apps.busy.retry'), onClick: onRetry, testId: 'addons-stale-retry' }}
      className="ao-callout"
      testId="addons-stale"
      data-kind={kind}
    />
  )
}
