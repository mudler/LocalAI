/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { revealById } from '../utils/reveal'
import { useState, useEffect, useCallback, useMemo, useRef } from 'react'
import { Link, Navigate, useLocation, useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { settingsApi, resourcesApi, brandingApi } from '../utils/api'
import { useBranding } from '../contexts/BrandingContext'
import { Button, Callout, EmptyState, LoadError, SearchField, PageLoading } from '../components/ui'
import { HubHeader } from '../components/hub/HubHeader'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'
import HomeUndoToast from '../components/home/HomeUndoToast'
import SettingField from '../components/settings/SettingField'
import BuiltinToolsSection from '../components/settings/BuiltinToolsSection'
import AddonUpgradeSettings from '../components/settings/AddonUpgradeSettings'
import ConnectorFilesSettings from '../components/settings/ConnectorFilesSettings'
import OwnerBuiltinToolsSection from '../components/settings/OwnerBuiltinToolsSection'
import PendingBar from '../components/settings/PendingBar'
import PromptCacheStatus from '../components/settings/PromptCacheStatus'
import ReplicationSection from '../components/settings/ReplicationSection'
import StorageSection from '../components/settings/StorageSection'
import { localizeField } from '../components/settings/localizeField'
import ClusterSettings from '../components/cluster/ClusterSettings'
import { useHubAuth } from '../components/hub/useHubAuth'
import { matchSections } from '../utils/clusterSettings'
import HistorySheet from '../components/settings/HistorySheet'
import Icon from '../components/Icon'
import { useAddonsWithSettings } from '../addons/useAddonRegistry'
import { AppIcon } from '../components/addons/AddonBits'
import { localizedText } from '../components/addons/addonState'
import { apiUrl } from '../utils/basePath'
import { LEGACY_NETWORK_HASH, addonSettingsAddress, legacySectionTarget } from '../utils/addonSettings'
import { NETWORK_POLICY, TOOL_PROVIDERS, hasControl, ownedByControl } from '../addons/hostControls'
import { formatBytes } from '../utils/format'
import { reclaimSaveError, storageFieldError } from '../utils/storageReclaim'
import { clusterCopyRefusal } from '../utils/promptCache'
import {
  FIELDS, GROUPS, OLD_SECTIONS, FIELD_BY_KEY, BLOCKS, getValue, setValue, isChanged, hasDefault, searchFields, normalizeLoaded, layoutFields, fieldsForInstall,
} from '../utils/settingsSchema'
import {
  pendingChanges, visibleChanges, runChecks, storageChecks, payloadFor, historyEntries,
  loadHistory, appendHistory, clearHistory, isMemoryConflict, withMemoryRevision,
} from '../utils/settingsPending'
import './settings.css'

const UNDO_MS = 10000
// The Add-ons group is not a group of runtime settings: it lists the add-ons
// that have settings, each a link to the Settings tab of its details.
const ADDONS_GROUP = 'addons'
// The Cluster group draws the cluster settings form, which keeps its own
// settings and saves itself (see components/cluster). It exists only when the
// cluster is enabled, and it sits after "Swarm and sharing" in the rail.
const CLUSTER_GROUP = 'cluster'

function AddonsGroup({ items, owner, children }) {
  const { t, i18n } = useTranslation('admin')
  return (
    <section aria-labelledby="st-group-title" data-testid="settings-addons">
      <h2 className="st-h2" id="st-group-title">{t('settings.addons.title')}<span className="st-sub">{t('settings.addons.hint')}</span></h2>
      {owner}
      {children?.length > 0 && <div className="st-list">{children}</div>}
      {items.length > 0 && <p className="st-note st-addons__intro">{t('settings.addons.intro')}</p>}
      {items.length > 0 && <ul className="st-addons">
        {items.map(({ app, usable }) => {
          const title = localizedText(app, 'title', i18n.language) || app.id
          const description = localizedText(app, 'description', i18n.language)
          return (
            <li key={app.id} className="st-addons__item" data-testid="settings-addon" data-app={app.id}>
              <AppIcon src={app.icon ? apiUrl(app.icon) : ''} id={app.id} name={title} size={32} />
              <div className="st-addons__words">
                <span className="st-row__label">{title}</span>
                {description && <span className="st-row__desc">{description}</span>}
                {!usable && <span className="st-note st-addons__off">{t('settings.addons.off')}</span>}
              </div>
              <Link className="dk-btn dk-btn--secondary dk-btn--sm" to={addonSettingsAddress(app.id)} data-testid="settings-addon-link" aria-label={t('settings.addons.openNamed', { name: title })}>
                {t('settings.addons.open')} <Icon name="arrow-right" />
              </Link>
            </li>
          )
        })}
      </ul>}
    </section>
  )
}

// Where the network of the commands lives: on the page of each add-on that
// draws the network-policy control. The Settings page keeps only a pointer.
function ControlledElsewhere({ apps }) {
  const { t, i18n } = useTranslation('admin')
  return (
    <div className="st-list st-tools" id="settings-egress" data-testid="settings-network-elsewhere">
      {apps.map(app => {
        const name = localizedText(app, 'title', i18n.language) || app.id
        return (
          <div key={app.id} className="st-row" data-app={app.id} data-testid="settings-network-addon">
            <div className="st-row__main">
              <div className="st-row__title"><span className="st-row__label">{t('settings.network.title')}</span></div>
              <p className="st-row__desc">{t('settings.network.where', { name })}</p>
            </div>
            <Link className="dk-btn dk-btn--secondary dk-btn--sm" to={addonSettingsAddress(app.id)} data-testid="settings-network-addon-link" aria-label={t('settings.addons.openNamed', { name })}>
              {t('settings.addons.open')} <Icon name="arrow-right" />
            </Link>
          </div>
        )
      })}
    </div>
  )
}

// How much memory is in use now, from /api/resources, with the threshold the
// reclaimer would act on. GPU memory when there is a GPU, RAM otherwise.
function MemoryNow({ resources, settings, onRefresh }) {
  let used = 0
  let total = 0
  let label = 'Memory'
  if (resources?.gpus?.length > 0) {
    used = resources.gpus.reduce((n, g) => n + (g.used_vram || 0), 0)
    total = resources.gpus.reduce((n, g) => n + (g.total_vram || 0), 0)
    label = resources.gpus.length > 1 ? `GPU memory (${resources.gpus.length} GPUs)` : 'GPU memory'
  } else if (resources?.ram) {
    used = resources.ram.used || 0
    total = resources.ram.total || 0
    label = 'RAM'
  }
  const pct = total > 0 ? Math.round((used / total) * 100) : 0
  const enabled = !!settings.memory_reclaimer_enabled
  const threshold = Math.round(getValue(FIELD_BY_KEY.memory_reclaimer_threshold, settings) * 100)
  return (
    <div className="st-now" data-testid="settings-memory-now">
      <Icon name="memory" aria-hidden="true" />
      <div className="st-now__text">
        {total > 0 ? (
          <p><strong>{label} now: {formatBytes(used)} of {formatBytes(total)}.</strong>{' '}
            {enabled ? `Eviction starts at ${threshold}%.` : 'Free memory automatically is off.'}</p>
        ) : (
          <p><strong>Memory use is not available.</strong> The server did not report how much memory is in use.</p>
        )}
        {total > 0 && (
          <div className="dk-progress" role="progressbar" aria-label={`${label} in use`} aria-valuemin="0" aria-valuemax="100" aria-valuenow={pct} style={{ '--dk-value': `${pct}%` }}>
            <span className="dk-progress-bar" />
          </div>
        )}
      </div>
      <button type="button" className="dk-btn dk-btn--ghost dk-btn--icon dk-btn--sm" aria-label="Refresh memory reading" onClick={onRefresh}>
        <Icon name="refresh" />
      </button>
    </div>
  )
}

export default function Settings() {
  const { addToast } = useOutletContext()
  const { t } = useTranslation('admin')
  const { t: tc } = useTranslation('cluster')
  const { features, featuresLoaded } = useHubAuth()
  const clusterOn = features.distributed === true
  // A worker pool (--accept-workers) is a single install with workers, so the
  // settings that place a load on a worker apply to it too.
  const poolOn = features.worker_pool === true
  const branding = useBranding()
  const [settings, setSettings] = useState(null)
  const [initial, setInitial] = useState(null)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState(null)
  const [saving, setSaving] = useState(false)
  const [resources, setResources] = useState(null)
  const [params] = useSearchParams()
  const location = useLocation()
  const { items: addonSettings, settled: addonsSettled } = useAddonsWithSettings()
  // ?group=<id> opens a group: the links of an add-on's Settings tab to the
  // server settings of its feature use it, with the block's id as the hash.
  const [group, setGroup] = useState(() => {
    const asked = params.get('group')
    return asked === ADDONS_GROUP || asked === CLUSTER_GROUP || GROUPS.some(g => g.id === asked) ? asked : GROUPS[0].id
  })
  const [query, setQuery] = useState('')
  // A link to the Cluster group on a server that has no cluster opens the first group.
  useEffect(() => {
    if (featuresLoaded && !clusterOn && group === CLUSTER_GROUP) setGroup(GROUPS[0].id)
  }, [featuresLoaded, clusterOn, group])
  const [showDiff, setShowDiff] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [history, setHistory] = useState(loadHistory)
  const [undo, setUndo] = useState(null)
  const [busyAsset, setBusyAsset] = useState(null)
  const searchRef = useRef(null)
  // The server's refusal of a storage setting, shown by the field and in the
  // Apply bar until the person edits again. The version re-reads the storage
  // figures after a save.
  const [storageError, setStorageError] = useState(null)
  const [storageVersion, setStorageVersion] = useState(0)
  const localize = useCallback((f) => localizeField(f, t), [t])

  const fetchResources = useCallback(async () => {
    try { setResources(await resourcesApi.get()) } catch { /* the memory line says it is unavailable */ }
  }, [])

  // A failed read shows in the page with Try again; it is not a toast.
  const liveRef = useRef(true)
  const loadSettings = useCallback(() => {
    setLoadError(null)
    return settingsApi.get()
      .then(data => { if (liveRef.current) { const loaded = normalizeLoaded(data); setSettings(loaded); setInitial(structuredClone(loaded)) } })
      .catch(err => { if (liveRef.current) setLoadError(err) })
      .finally(() => { if (liveRef.current) setLoading(false) })
  }, [])

  useEffect(() => {
    liveRef.current = true
    loadSettings()
    fetchResources()
    return () => { liveRef.current = false }
  }, [loadSettings, fetchResources])

  // A link followed while the page is open changes the group too. The first
  // visit is left to the initial state: reading the URL again there would undo
  // the fallback above for a group this server does not have.
  const seenVisit = useRef(location.key)
  useEffect(() => {
    if (seenVisit.current === location.key) return
    seenVisit.current = location.key
    const asked = new URLSearchParams(location.search).get('group')
    if (asked === ADDONS_GROUP || asked === CLUSTER_GROUP || GROUPS.some(g => g.id === asked)) setGroup(asked)
  }, [location.key, location.search])

  // A hash names a block or a field of the open group (#settings-egress): bring
  // it into view once the settings are drawn, opening the disclosure it is in.
  const ready = Boolean(settings)
  useEffect(() => {
    if (!ready || !location.hash || location.hash.startsWith('#ad-section-')) return
    const id = decodeURIComponent(location.hash.slice(1))
    requestAnimationFrame(() => revealById(id))
  }, [ready, location.hash, location.key])

  const changes = useMemo(() => pendingChanges(initial, settings), [initial, settings])
  const visible = useMemo(() => visibleChanges(changes), [changes])
  const checks = useMemo(() => (settings ? [...runChecks(changes, initial, settings), ...storageChecks(changes, localize, t)] : []), [changes, initial, settings, localize, t])
  const pendingKeys = useMemo(() => new Set(visible.map(c => c.field.key)), [visible])
  const isDirty = visible.length > 0

  // Closing the diff when nothing is pending, so it does not reopen on the
  // next edit.
  useEffect(() => { if (!isDirty) setShowDiff(false) }, [isDirty])

  const assets = useMemo(() => ({
    state: (kind) => {
      const url = { logo: branding.logoUrl, logo_horizontal: branding.logoHorizontalUrl, favicon: branding.faviconUrl }[kind] || ''
      // An image of an add-on is under the same route but cannot be reset here.
      return { url, custom: !!url && url.startsWith('/branding/asset/') && !url.includes('?v=addon-'), busy: busyAsset === kind }
    },
    upload: async (kind, file) => {
      setBusyAsset(kind)
      try {
        await brandingApi.uploadAsset(kind, file)
        await branding.refresh()
        addToast('Asset uploaded', 'success')
      } catch (err) {
        addToast(`Upload failed: ${err.message}`, 'error')
      } finally { setBusyAsset(null) }
    },
    reset: async (kind) => {
      setBusyAsset(kind)
      try {
        await brandingApi.deleteAsset(kind)
        await branding.refresh()
        addToast('Reset to default', 'success')
      } catch (err) {
        addToast(`Reset failed: ${err.message}`, 'error')
      } finally { setBusyAsset(null) }
    },
  }), [branding, busyAsset, addToast])

  const apply = async () => {
    if (!isDirty || saving) return
    setSaving(true)
    setStorageError(null)
    try {
      const body = payloadFor(changes, settings)
      const reply = await settingsApi.save(body)
      const before = initial
      // The next save of a memory setting names the revision this one made.
      const saved = withMemoryRevision(settings, reply)
      setSettings(saved)
      setInitial(structuredClone(saved))
      setHistory(appendHistory(historyEntries(changes)))
      setStorageVersion(v => v + 1)
      // Name and tagline reach the sidebar, footer and tab title without a reload.
      branding.refresh()
      // The undo toast is the confirmation: a second toast would sit on it.
      setUndo({ changes, before, id: Date.now() })
    } catch (err) {
      failedSave(err)
    } finally {
      setSaving(false)
    }
  }

  // A save from a stale read of the cluster memory settings is refused: show
  // the values in force now and ask to apply again.
  const failedSave = (err) => {
    if (isMemoryConflict(err)) {
      addToast(t('settings.memoryConflict'), 'warning')
      loadSettings()
      return
    }
    // The server stores nothing of a refused save, so only the switch goes
    // back and the other drafts stay.
    const noCopy = clusterCopyRefusal(err)
    if (noCopy) {
      const message = t(`promptCacheCluster.reason.${noCopy}`)
      setSettings(prev => ({ ...prev, prompt_cache_cluster: initial.prompt_cache_cluster }))
      setStorageError({ key: 'prompt_cache_cluster', message })
      addToast(message, 'error')
      return
    }
    const refused = reclaimSaveError(err)
    if (refused) {
      setStorageError(refused)
      return
    }
    addToast(t('settings.saveFailed', { message: err.message }), 'error')
  }

  // Undo is a second save of the values the server held before. It is not a
  // rollback: anything the settings changed meanwhile stays changed.
  const undoApply = async () => {
    const entry = undo
    setUndo(null)
    if (!entry) return
    const restore = (obj) => {
      let next = obj
      for (const c of entry.changes) if (!c.silent) next = setValue(c.field, next, c.from)
      if (entry.changes.some(c => c.silent)) {
        next = { ...next, watchdog_enabled: !!(next.watchdog_idle_enabled || next.watchdog_busy_enabled) }
      }
      return next
    }
    const restoredInitial = restore(initial)
    try {
      const reply = await settingsApi.save(payloadFor(entry.changes, restoredInitial))
      setInitial(withMemoryRevision(restoredInitial, reply))
      setSettings(prev => withMemoryRevision(restore(prev), reply))
      const reverted = entry.changes.map(c => ({ ...c, from: c.to, to: c.from }))
      setHistory(appendHistory(historyEntries(reverted)))
      setStorageVersion(v => v + 1)
      branding.refresh()
      addToast('Previous values saved again', 'success')
    } catch (err) {
      failedSave(err)
    }
  }

  const discard = () => { setSettings(structuredClone(initial)); setShowDiff(false); setStorageError(null) }

  const revertEntry = (entry) => {
    const field = FIELD_BY_KEY[entry.key]
    if (!field) return
    setSettings(prev => setValue(field, prev, entry.from))
    setHistoryOpen(false)
    setQuery('')
    setGroup(field.group)
  }

  const onChange = (next) => { setSettings(next); setStorageError(null) }

  const switchOnReclaim = (category) => {
    // After the dialog has given the focus back to its opener.
    requestAnimationFrame(() => {
      const control = document.getElementById(`st-reclaim_${category}_enabled`)
      control?.scrollIntoView({ block: 'center' })
      control?.focus()
    })
  }

  // The sections of add-ons were at the end of this page, under the anchor
  // #ad-section-<addon>-<contribution>. That address opens the add-on's
  // Settings tab now.
  const legacy = legacySectionTarget(location.hash, addonSettings.map(x => x.app.id))
  const networkApps = addonSettings.filter(x => x.usable && hasControl(x.app, NETWORK_POLICY)).map(x => x.app)
  const toolLinks = new Set(addonSettings.filter(x => x.usable && hasControl(x.app, TOOL_PROVIDERS)).map(x => x.app.id))
  if (location.hash === LEGACY_NETWORK_HASH) {
    // The network block moved to the page of the add-on that runs commands.
    if (!addonsSettled) return <div className="page page--medium st-page"><PageLoading /></div>
    if (networkApps.length > 0) return <Navigate to={addonSettingsAddress(networkApps[0].id)} replace />
  }
  if (legacy) {
    // Wait for the list, so an add-on id with a dash is found whole.
    if (!addonsSettled) return <div className="page page--medium st-page"><PageLoading /></div>
    return <Navigate to={addonSettingsAddress(legacy)} replace />
  }

  if (loading) return <div className="page page--medium st-page"><PageLoading /></div>
  if (!settings) {
    return (
      <div className="page page--medium st-page">
        <h1 className="dk-sr-only">{t('settings.title')}</h1>
        <LoadError title={t('settings.loadFailedTitle')} error={loadError} onRetry={loadSettings} />
      </div>
    )
  }

  const searching = query.trim().length > 0
  // A setting that a host control draws is on the add-on's page, not here. In
  // distributed mode a frontend never reclaims models, so it has no settings
  // for it. A setting that acts only on a distributed frontend is left out on
  // a single install, unless that install accepts workers.
  const onPage = f => !ownedByControl(f.key)
    && !(settings.addon_host_settings_authority && f.key === 'auto_upgrade_addons')
    && !(clusterOn && f.category === 'models')
    && !(f.distributed && !clusterOn)
    && !(f.cluster && !clusterOn && !poolOn)
  const results = searching ? searchFields(query, settings, localize).filter(onPage) : []
  const fields = fieldsForInstall(FIELDS, { distributed: clusterOn })
  const withDefaults = fields.filter(f => hasDefault(f) && onPage(f))
  const changedFromDefault = withDefaults.filter(f => isChanged(f, settings)).length
  // The Add-ons group always exists: it holds the add-on settings of the host
  // (updates, connector files) next to the list of add-ons with settings.
  const showAddons = true
  const onAddons = group === ADDONS_GROUP && showAddons
  const onCluster = group === CLUSTER_GROUP && clusterOn
  // The sections of the cluster form that a search finds.
  const clusterFound = searching && clusterOn ? matchSections(query, id => `${tc(`${id}.title`)} ${tc('group.title')}`) : []
  const replicationFound = searching && [t('replication.group.label'), t('replication.group.hint'), 'replication backup'].join(' ').toLowerCase().includes(query.trim().toLowerCase())
  const shown = results.length + clusterFound.length + Number(replicationFound)
  const pageFields = fields.filter(onPage).length
  const addonFields = fields.filter(f => f.group === ADDONS_GROUP && onPage(f))
  const groupFields = onAddons || onCluster ? [] : fields.filter(f => f.group === group && onPage(f))
  const active = GROUPS.find(g => g.id === group) || GROUPS[0]
  const clusterButton = clusterOn && (
    <button
      key={CLUSTER_GROUP} type="button" className="st-group"
      aria-current={!searching && onCluster ? 'true' : undefined}
      data-group={CLUSTER_GROUP}
      onClick={() => { setQuery(''); setGroup(CLUSTER_GROUP) }}
    >
      <span className="st-group__label">{tc('group.title')}</span>
    </button>
  )

  const countFor = (g) => fields.filter(f => f.group === g.id && onPage(f) && isChanged(f, settings)).length
  const draftIn = (g) => fields.some(f => f.group === g.id && pendingKeys.has(f.key))

  const renderField = (field, showWhere) => {
    const problem = pendingKeys.has(field.key) ? storageFieldError(field, getValue(field, settings)) : ''
    const refused = storageError?.key === field.key ? storageError.message : null
    return (
      <SettingField
        key={field.key} field={localize(field)} settings={settings} onChange={onChange} assets={assets}
        showWhere={showWhere} pending={pendingKeys.has(field.key)}
        error={problem ? t(`storage.errors.${problem}`) : refused}
      />
    )
  }
  const groupText = (g) => (g.i18n ? { label: t(`${g.i18n}.label`), hint: t(`${g.i18n}.hint`) } : g)

  let lastWas = null
  let lastBlock = null
  return (
    <div className="page page--medium st-page" data-testid="settings-page">
      <UnsavedChangesGuard when={isDirty} />

      {/* The header above says what the page does; the title is a section
          title under it, like every page under the Administration tabs. */}
      <h1 className="st-title">{t('settings.title')}</h1>
      <HubHeader supporting={<p className="st-lede">{t('settings.subtitle')}. Edits wait here until you apply them.</p>} />

      <div className="st-bar">
        <SearchField
          ref={searchRef} className="st-search" value={query} onChange={setQuery}
          label={`Search all ${pageFields} settings`}
          onKeyDown={e => { if (e.key === 'Escape' && query) { e.preventDefault(); setQuery('') } }}
        />
        <p className="st-bar__count" data-testid="settings-changed-count">
          <strong className="st-bar__n">{changedFromDefault}</strong> changed from default
        </p>
        <Button size="sm" icon="history" className="st-bar__history" onClick={() => setHistoryOpen(true)}>History</Button>
      </div>

      <div className="st-layout">
        <nav className="st-groups" aria-label="Setting groups">
          {GROUPS.flatMap(g => {
            const n = countFor(g)
            const button = (
              <button
                key={g.id} type="button" className="st-group"
                aria-current={!searching && group === g.id ? 'true' : undefined}
                data-group={g.id}
                onClick={() => { setQuery(''); setGroup(g.id) }}
              >
                <span className="st-group__label">{groupText(g).label}</span>
                {draftIn(g) && <span className="dk-dot dk-dot--warn" title="Has a draft" role="img" aria-label="Has a draft" />}
                {n > 0 && <span className="st-group__count" title={`${n} changed from default`}>{n}<span className="dk-sr-only"> changed from default</span></span>}
              </button>
            )
            return g.id === 'swarm' && clusterButton ? [button, clusterButton] : [button]
          })}
          {showAddons && (
            <button
              type="button" className="st-group"
              aria-current={!searching && onAddons ? 'true' : undefined}
              data-group={ADDONS_GROUP}
              onClick={() => { setQuery(''); setGroup(ADDONS_GROUP) }}
            >
              <span className="st-group__label">{t('settings.addons.title')}</span>
              {draftIn({ id: ADDONS_GROUP }) && <span className="dk-dot dk-dot--warn" title="Has a draft" role="img" aria-label="Has a draft" />}
              {addonSettings.length > 0 && <span className="st-group__count" title={t('settings.addons.count', { count: addonSettings.length })}>{addonSettings.length}<span className="dk-sr-only"> {t('settings.addons.count', { count: addonSettings.length })}</span></span>}
            </button>
          )}
        </nav>

        <div className="st-content">
          {searching ? (
            <section aria-label="Search results">
              <h2 className="st-h2" data-testid="settings-results-title">
                {shown === 0 ? 'No settings found' : `${shown} ${shown === 1 ? 'setting' : 'settings'} for “${query.trim()}”`}
                {shown > 0 && <span className="st-sub">across all groups</span>}
              </h2>
              {shown === 0 ? (
                <EmptyState
                  variant="no-results"
                  body={<>Nothing matches. Try a word from the setting&apos;s name, its description, its key, or the section it used to be in, such as {OLD_SECTIONS.watchdog}.</>}
                  actions={<Button variant="ghost" size="sm" onClick={() => setQuery('')}>Clear search</Button>}
                />
              ) : (
                <>
                  {results.length > 0 && <div className="st-list" data-testid="settings-results">{results.map(f => renderField(f, true))}</div>}
                  {replicationFound && <Button variant="secondary" onClick={() => { setQuery(''); setGroup('replication') }}>{t('replication.group.label')}</Button>}
                  {clusterFound.length > 0 && (
                    <div className="st-cluster-results" data-testid="settings-cluster-results">
                      <h3 className="st-h3">{tc('group.title')}</h3>
                      <ClusterSettings sections={clusterFound} />
                    </div>
                  )}
                </>
              )}
            </section>
          ) : onAddons ? (
            <AddonsGroup
              items={addonSettings}
              owner={settings.addon_host_settings_authority && <><AddonUpgradeSettings /><ConnectorFilesSettings /></>}
            >
              {addonFields.map(f => renderField(f, false))}
            </AddonsGroup>
          ) : onCluster ? (
            <section aria-labelledby="st-group-title" data-testid="settings-cluster">
              <h2 className="st-h2" id="st-group-title">{tc('group.title')}<span className="st-sub">{tc('group.hint')}</span></h2>
              <ClusterSettings />
            </section>
          ) : group === 'replication' ? (
            <section aria-labelledby="st-group-title" data-testid="settings-replication">
              <h2 className="st-h2" id="st-group-title">{groupText(active).label}<span className="st-sub">{groupText(active).hint}</span></h2>
              <ReplicationSection addon={params.get('addon')} />
            </section>
          ) : group === 'storage' ? (
            <section aria-labelledby="st-group-title">
              <h2 className="st-h2" id="st-group-title">{groupText(active).label}<span className="st-sub">{groupText(active).hint}</span></h2>
              <StorageSection
                distributed={clusterOn} ready={featuresLoaded} version={storageVersion}
                renderField={f => renderField(f, false)} onSwitchOn={switchOnReclaim}
              />
            </section>
          ) : (
            <section aria-labelledby="st-group-title">
              <h2 className="st-h2" id="st-group-title">{active.label}<span className="st-sub">{active.hint}</span></h2>
              {group === 'memory' && settings.memory_scope === 'cluster' && (
                <Callout testId="settings-memory-cluster">{t('settings.memoryCluster')}</Callout>
              )}
              {group === 'memory' && <MemoryNow resources={resources} settings={settings} onRefresh={fetchResources} />}
              {group === 'access' && (
                <p className="st-note">Sign-in, users, invites and per-user API keys are under Access when authentication is on.</p>
              )}
              {group === 'tools' && (settings.addon_host_settings_authority
                ? <OwnerBuiltinToolsSection settings={settings} onChange={onChange} addonLinks={toolLinks} />
                : <BuiltinToolsSection settings={settings} onChange={onChange} addonLinks={toolLinks} />)}
              {group === 'tools' && networkApps.length > 0 && <ControlledElsewhere apps={networkApps} />}
              <div className="st-list">
                {layoutFields(groupFields.filter(f => f.custom !== group)).map(item => {
                  if (item.advanced) {
                    // The advanced limits of a block: closed unless one of
                    // them differs from its default or waits to be applied.
                    const open = item.advanced.some(f => isChanged(f, settings) || pendingKeys.has(f.key))
                    return (
                      <details key={`${item.block}-advanced`} className="st-advanced" open={open || undefined} data-testid={`settings-advanced-${item.block}`}>
                        <summary className="st-advanced__summary">{BLOCKS[item.block]?.advanced || 'Advanced'}</summary>
                        <div className="st-list">{item.advanced.map(f => <div key={f.key} className="st-item">{renderField(f, false)}</div>)}</div>
                      </details>
                    )
                  }
                  const f = item.field
                  let head = group === 'agents' && f.was !== lastWas ? OLD_SECTIONS[f.was] : null
                  lastWas = f.was
                  if (f.block && f.block !== lastBlock) head = BLOCKS[f.block]?.label || head
                  lastBlock = f.block
                  return (
                    <div key={f.key} className="st-item" data-block={f.block || undefined}>
                      {head && <h3 className="st-h3">{head}</h3>}
                      {renderField(f, false)}
                    </div>
                  )
                })}
              </div>
              {group === 'memory' && <PromptCacheStatus addToast={addToast} />}
            </section>
          )}
        </div>
      </div>

      {isDirty && (
        <PendingBar
          changes={visible.map(c => ({ ...c, field: localize(c.field) }))} checks={checks} saving={saving} showDiff={showDiff}
          onToggleDiff={() => setShowDiff(v => !v)} onApply={apply} onDiscard={discard}
          error={storageError?.message}
          note={visible.some(c => c.field.group === 'storage') ? t('storage.pendingNote') : null}
        />
      )}

      {historyOpen && (
        <HistorySheet
          entries={history} onRevert={revertEntry} onClose={() => setHistoryOpen(false)} localize={localize}
          onClear={() => setHistory(clearHistory())}
        />
      )}

      {undo && (
        <HomeUndoToast
          key={undo.id} duration={UNDO_MS} testId="settings-undo-toast"
          message={`${t('settings.saved')} (${visibleChanges(undo.changes).length} ${visibleChanges(undo.changes).length === 1 ? 'change' : 'changes'}). Undo saves the old values again.`}
          undoLabel="Undo" dismissLabel="Dismiss"
          onUndo={undoApply} onExpire={() => setUndo(null)}
        />
      )}
    </div>
  )
}
