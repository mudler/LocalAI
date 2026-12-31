import ModelLaunch from '../addons/ModelLaunch'
// eslint-disable-next-line no-unused-vars
import { useState, useCallback, useEffect, useLayoutEffect, useRef, Suspense, useMemo } from 'react'
// eslint-disable-next-line no-unused-vars
import { Link, Outlet, useMatch, useNavigate, useOutletContext, useLocation, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { fromState } from '../utils/editorNav'
import { modelPath } from '../utils/entityLinks'
import { modelsApi, systemApi } from '../utils/api'
import { deleteModel as deleteAndWatch } from '../utils/modelDelete'
import { safeHref } from '../utils/url'
import { useDebouncedCallback } from '../hooks/useDebounce'
import { useOperations } from '../hooks/useOperations'
import { useResources } from '../hooks/useResources'
import { useFacetCounts } from '../hooks/useFacetCounts'
import { useModelRemoval } from '../hooks/useModelRemoval'
import { rememberSize } from '../hooks/useModelSizes'
import { modelBudget } from '../utils/modelBudget'
import { UNDO_MS } from '../utils/cleanupPlan'
import { diskState, fitFor, fitStyle, leavesFree, gbLabel, gbNumber } from '../utils/modelLedger'
import SearchableSelect from '../components/SearchableSelect'
import RecommendedModels from '../components/RecommendedModels'
// eslint-disable-next-line no-unused-vars
import ExploreTable from '../components/models/ExploreTable'
import FacetBar from '../components/models/FacetBar'
import DiskStrip from '../components/models/DiskStrip'
import { ActiveFilters, ContextControl, ContextSlider, DensityToggle, FiltersControl, ShortcutsHelp } from '../components/models/LedgerToolbar'
import ActionMenu from '../components/ActionMenu'
import { usePhone } from '../hooks/usePhone'
// eslint-disable-next-line no-unused-vars
import CleanupSheet from '../components/models/CleanupSheet'
import { useLedgerKeys } from '../components/models/rowKeys'
// eslint-disable-next-line no-unused-vars
import HomeUndoToast from '../components/home/HomeUndoToast'
import InstalledModels, { ModelLifecycleDetailShell, modelUseCases } from './InstalledModels'
import { formatBytes } from '../utils/format'
import { groupForEntity } from '../utils/entityGroups'
import { renderMarkdown, stripMarkdown } from '../utils/markdown'
import React from 'react'
import { addFlag, removeFlag, FALLBACK_MS } from '../utils/installFlags'
import Icon from '../components/Icon'
// eslint-disable-next-line no-unused-vars
import { Button, Callout, EmptyState, PageHeader, StatusChip, Switch, Tag } from '../components/ui'
import SideSheet from '../components/SideSheet'
import ConnectRemote, { doneMessageParts } from '../components/remotes/ConnectRemote'
import RemotesView from '../components/remotes/RemotesView'
import { useRemotes } from '../hooks/useRemotes'
import { idsText } from '../utils/remotes'
import { useAuth } from '../context/AuthContext'
import KindLibraries from '../components/catalog/KindLibraries'
import { sourceState } from '../components/catalog/catalogState'
// eslint-disable-next-line no-unused-vars
import RemoteNotice from '../components/models/RemoteNotice'
import { readStored, writeStored } from '../utils/storage'
import { sourceText } from '../utils/modelSearch'
import SourceFilters from '../components/models/SourceFilters'
import SourcesPanel from '../components/models/SourcesPanel'
import { useSearchSources, useRemoteSearches, useRemoteDetails, useRemoteInstalls } from '../hooks/useRemoteModels'
import {
  BUILTIN_SOURCES, nextEnabled, remoteSourcesFrom, allSourcesFrom, REMOTE_PAGE_STEP, REMOTE_SECTION_STEP, remoteSource, remoteRow, remoteVariantData, defaultVariantFile, estimateOfVariant,
  installBlock, remoteFitsVisible, canLoadMore, nextLimit, parseRemoteKey,
} from '../utils/remoteModels'
import { filterRowsBySource } from '../components/catalog/catalogState'
import { useInstallGuard, useInstallPlan, useGalleryInstallSize } from '../hooks/useInstallStorage'
import { galleryInstallSize, remoteInstallSize, storageLimitOf } from '../utils/installStorage'
import { InstallGuardDialog, InstallHeadsUp, StorageLimitFailure } from '../components/models/StorageNotices'
import './models-ledger.css'


// The ledger pages through the gallery thirty rows at a time: enough for the
// groups to mean something, few enough that a page of estimates arrives fast.
const PAGE_SIZE = 30
// The status chip tone of a variant's fit verdict (utils/remoteModels.js).
const FIT_CHIP_TONE = { success: 'ok', warning: 'warn', error: 'error' }

// How many estimates to have in flight at once. See the fetch effect: this
// exists to leave connections free for whatever the user clicks next.
const ESTIMATE_CONCURRENCY = 4

const CHART_HEIGHT = 96
const CHART_LABEL_ROOM = 15

// The first step is the server's estimate default (DEFAULT_ESTIMATE_CONTEXT_SIZE).
const CONTEXT_SIZES = [8192, 16384, 32768, 65536, 131072, 262144]
const CONTEXT_LABELS = ['8K', '16K', '32K', '64K', '128K', '256K']
const FITS_FILTER_STORAGE_KEY = 'models.fits-filter'
const COLLAPSE_VARIANTS_STORAGE_KEY = 'models.collapse-variants'
const DENSITY_STORAGE_KEY = 'models.density'
// The keys of earlier builds, carried over on the first read.
const OLD_KEYS = { [FITS_FILTER_STORAGE_KEY]: ['localai-models-fits-filter'], [COLLAPSE_VARIANTS_STORAGE_KEY]: ['localai-models-collapse-variants-filter'], [DENSITY_STORAGE_KEY]: ['localai-models-density'] }
const readPref = (key) => readStored(key, OLD_KEYS[key])
// The deduplicated gallery is what a user asking "what can I install" wants, so
// that is the default. The control exists for the other job: browsing every
// build the gallery holds, which the collapsed view makes impossible however
// many pages you turn.
const COLLAPSE_VARIANTS_DEFAULT = true

// How many listing rows to ask for when resolving one variant's gallery entry
// by exact name. The term is the full name, so the entry is always in the
// match set; the page size only has to be wide enough that the fuzzy matches
// sharing that name's prefix cannot push it past the first page.
const VARIANT_DETAIL_SEARCH_ITEMS = 100

// Only 'on'/'off' counts as a choice. An earlier build wrote '1'/'0' from an
// effect that ran on mount, so those values record that the page was opened
// rather than that anyone picked a view, and honouring them would pin a
// visitor to a default they never chose.
const readCollapseVariantsPreference = () => {
  const stored = readPref(COLLAPSE_VARIANTS_STORAGE_KEY)
  if (stored === 'on') return true
  if (stored === 'off') return false
  return COLLAPSE_VARIANTS_DEFAULT
}

const readDensity = () => {
  return readPref(DENSITY_STORAGE_KEY) === 'compact' ? 'compact' : 'comfortable'
}

const FILTERS = [
  { key: '', labelKey: 'filters.all', icon: 'layers' },
  { key: 'chat', labelKey: 'filters.llm', icon: 'brain' },
  { key: 'image', labelKey: 'filters.image', icon: 'image' },
  { key: 'video', labelKey: 'filters.video', icon: 'video' },
  { key: '3d', labelKey: 'filters.threed', icon: 'cube' },
  { key: '3d_animation', labelKey: 'filters.threedAnimation', icon: 'walk' },
  { key: 'motion', labelKey: 'filters.motion', icon: 'walk' },
  { key: 'forecast', labelKey: 'filters.forecast', icon: 'chart-line' },
  { key: 'multimodal', labelKey: 'filters.multimodal', icon: 'shapes' },
  { key: 'vision', labelKey: 'filters.vision', icon: 'eye' },
  { key: 'tts', labelKey: 'filters.tts', icon: 'mic' },
  { key: 'transcript', labelKey: 'filters.stt', icon: 'headphones' },
  { key: 'diarization', labelKey: 'filters.diarization', icon: 'users' },
  { key: 'sound_classification', labelKey: 'filters.soundClassification', icon: 'ear' },
  { key: 'sound_generation', labelKey: 'filters.soundGen', icon: 'music' },
  { key: 'audio_transform', labelKey: 'filters.audioTransform', icon: 'sliders' },
  { key: 'realtime_audio', labelKey: 'filters.realtimeAudio', icon: 'broadcast' },
  { key: 'embeddings', labelKey: 'filters.embedding', icon: 'bounding-box' },
  { key: 'rerank', labelKey: 'filters.rerank', icon: 'sort' },
  { key: 'detection', labelKey: 'filters.detection', icon: 'target' },
  { key: 'vad', labelKey: 'filters.vad', icon: 'waveform' },
  { key: 'token_classify', labelKey: 'filters.ner', icon: 'tag' },
]
const FACET_KEYS = FILTERS.map(f => f.key)

function ModelsTabs({ activeView, searchParams, installedCount, remotesCount, showRemotes, t }) {
  const hrefFor = view => {
    const next = new URLSearchParams(searchParams)
    if (view === 'installed' || view === 'remotes') next.set('view', view)
    else next.delete('view')
    const query = next.toString()
    return `/app/models${query ? `?${query}` : ''}`
  }

  return (
    <nav className="dk-hubtabs models-tabs" aria-label={t('lifecycle.navLabel')} data-testid="models-tabs">
      <Link
        className="dk-hubtab"
        to={hrefFor('explore')}
        aria-current={activeView === 'explore' ? 'page' : undefined}
      >
        <span>{t('lifecycle.views.explore')}</span>
      </Link>
      <Link
        className="dk-hubtab"
        to={hrefFor('installed')}
        aria-current={activeView === 'installed' ? 'page' : undefined}
      >
        <span>{t('lifecycle.views.installed')}</span>
        {installedCount > 0 && <span className="dk-hubtab-count">{installedCount}</span>}
      </Link>
      {showRemotes && (
        <Link
          className="dk-hubtab"
          to={hrefFor('remotes')}
          aria-current={activeView === 'remotes' ? 'page' : undefined}
          data-testid="models-tab-remotes"
        >
          <span>{t('remotes.tab')}</span>
          {remotesCount > 0 && <span className="dk-hubtab-count">{remotesCount}</span>}
        </Link>
      )}
    </nav>
  )
}

export default function Models() {
  const { addToast } = useOutletContext()
  const navigate = useNavigate()
  const location = useLocation()
  // A model's page is a child route: this component stays mounted, hidden, so
  // the list is exactly as it was when the page closes.
  const detailOpen = !!useMatch('/app/models/:id')
  const { t, i18n } = useTranslation('models')
  const { t: tc } = useTranslation('common')
  const lang = i18n.resolvedLanguage || i18n.language || 'en'
  const { operations, dismissFailedOp } = useOperations()
  const { resources } = useResources()
  const [liveParams, setSearchParams] = useSearchParams()
  // The list's own state lives in its address (view, search, state, selection).
  // While a model's page is open the address is that page's, so the list keeps
  // reading the one it had, and is exactly as it was when the page closes.
  const frozenParams = useRef(liveParams)
  if (!detailOpen) frozenParams.current = liveParams
  const searchParams = frozenParams.current
  const { isAdmin } = useAuth()
  // The list of remotes is for administrators; nobody else sees the tab.
  const activeView = searchParams.get('view') === 'installed'
    ? 'installed'
    : searchParams.get('view') === 'remotes' && isAdmin ? 'remotes' : 'explore'
  const installedState = ['running', 'idle', 'disabled', 'pinned', 'distributed', 'remote', 'atrisk'].includes(searchParams.get('state'))
    ? searchParams.get('state')
    : 'all'
  const [models, setModels] = useState([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  // Galleries the server could not read. The rest of the list is still shown.
  const [sourceWarnings, setSourceWarnings] = useState([])
  const [page, setPage] = useState(1)
  const [totalPages, setTotalPages] = useState(1)
  const [search, setSearch] = useState(() => searchParams.get('q') || '')
  const [filters, setFilters] = useState([])
  const [sort, setSort] = useState('')
  const [order, setOrder] = useState('asc')
  const [installing, setInstalling] = useState(new Map())
  const [installedProfiles, setInstalledProfiles] = useState({})
  const [expandedFiles, setExpandedFiles] = useState(false)
  // Which model the inspector is showing, or null for the discovery shelves. It
  // lives in the URL so a model is linkable and so Back steps out of the detail
  // rather than off the page.
  const selectedName = searchParams.get('model')
  const urlSearch = searchParams.get('q') || ''
  const [stats, setStats] = useState({ total: 0, installed: 0, repositories: 0 })
  // Distinguishes "nothing installed" from "not asked yet". The recommendations
  // panel defaults off the installed count, so it must not read the initial 0.
  const [statsLoaded, setStatsLoaded] = useState(false)
  const [backendFilter, setBackendFilter] = useState('')
  const [allBackends, setAllBackends] = useState([])
  const [backendUsecases, setBackendUsecases] = useState({})
  const [estimates, setEstimates] = useState({})
  // Models whose estimate is in flight, so a row can say it is still working
  // rather than silently showing nothing where a size will appear.
  const [pendingEstimates, setPendingEstimates] = useState(() => new Set())
  const [contextSize, setContextSize] = useState(CONTEXT_SIZES[0])
  const [density, setDensity] = useState(readDensity)
  const [sheetOpen, setSheetOpen] = useState(false)
  // Below 640 px the filters live in a bottom sheet behind one button, and the
  // library and the context length move into it.
  const phone = usePhone()
  const { t: ta } = useTranslation('addons')
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  // The model libraries, for the library menu. Settings links here with
  // ?libraries=1 to land on the open panel.
  const [libraries, setLibraries] = useState([])
  const [librariesOpen, setLibrariesOpen] = useState(() => new URLSearchParams(location.search).get('libraries') === '1')
  // Bumped when a removal finishes, so the Installed table and the cleanup
  // sheet read the list again.
  const [refreshToken, setRefreshToken] = useState(0)
  const [librarySource, setLibrarySource] = useState(null)
  // The picked library went off or was removed in the panel: the page goes
  // back to All instead of filtering by a library the menu no longer lists.
  useEffect(() => {
    if (librarySource && !libraries.some(src => src.id === librarySource.id && sourceState(src) === 'enabled')) setLibrarySource(null)
  }, [libraries, librarySource])
  // An online source (Hugging Face, Pirate Face) in place of the gallery. It is
  // in the address, so a search is linkable and Back leaves it.
  //
  // The choice is held in state as well as in the address: a router update is
  // not committed the moment it is made, and a keystroke right after a click
  // builds its address from the one before it. The state is what the page reads;
  // the address follows it and is read back only when the user navigates.
  // The sources come from the server: Hugging Face, and the sources that
  // add-ons provide, each on or off for this person.
  const searchSources = useSearchSources()
  const sources = useMemo(() => remoteSourcesFrom(searchSources.overview), [searchSources.overview])
  const installedSources = useMemo(() => allSourcesFrom(searchSources.overview), [searchSources.overview])
  const missingSources = searchSources.overview?.missing || []
  const [sourcesOpen, setSourcesOpen] = useState(false)
  const [sourcesError, setSourcesError] = useState(false)
  const sourceName = (src) => t(`remote.sources.${src.id}`, { defaultValue: sourceText(src, lang) })
  const urlSource = remoteSource(searchParams.get('source'), sources)?.id || ''
  const [remoteId, setRemoteId] = useState(urlSource)
  const sourceRef = useRef(remoteId)
  sourceRef.current = remoteId
  const seenUrlSource = useRef(urlSource)
  useEffect(() => {
    if (seenUrlSource.current === urlSource) return
    seenUrlSource.current = urlSource
    setRemoteId(urlSource)
  }, [urlSource])
  const remote = remoteSource(remoteId, sources)
  // The debounced term of the online sources, whichever way they are shown:
  // alone under a source chip, or as sections under All.
  const [remoteTerm, setRemoteTerm] = useState(() => (searchParams.get('q') || '').trim())
  const [remoteLimit, setRemoteLimit] = useState(REMOTE_PAGE_STEP)
  // Under All each online source is a section with its own row count and its
  // own retry.
  const [sectionLimits, setSectionLimits] = useState({})
  // What the person set in the filters that sources declare, by source.
  const [filterValues, setFilterValues] = useState({})
  const [sectionReloads, setSectionReloads] = useState({})
  const [ggufOnly, setGgufOnly] = useState(true)
  const [remoteReload, setRemoteReload] = useState(0)
  // The build picked in the inspector, by row key; absent means the recommended one.
  const [chosenFiles, setChosenFiles] = useState({})
  // Rows a finished import turned into installed models, by row key.
  const [remoteInstalled, setRemoteInstalled] = useState({})
  const searchRef = useRef(null)
  // True once any listing has come back. Distinguishes a cold start, which has
  // nothing to keep on screen, from a refetch, which does.
  const loadedOnce = useRef(false)
  // Variant descriptions, keyed by model name. The listing only tells us
  // whether an entry declares any; describing them costs the server a network
  // probe per variant, so we ask for one entry at a time and keep the answer
  // for the rest of the page session.
  const [variantData, setVariantData] = useState({})
  // Gallery entries behind individual variants, keyed by variant name. The
  // variant description carries only what ranking needs, and a variant the
  // collapse hides has no listing row of its own, so this is the only place
  // its description, licence, tags, links and files become reachable.
  const [variantDetails, setVariantDetails] = useState({})
  const [fitsFilter, setFitsFilter] = useState(() => {
    return readPref(FITS_FILTER_STORAGE_KEY) === '1'
  })
  // Collapses the listing to one row per model by hiding the individual builds
  // another entry already offers as variants. Server-side, unlike fitsFilter,
  // because the listing paginates and a client-side narrowing would leave the
  // page count describing the unfiltered set.
  const [collapseVariants, setCollapseVariants] = useState(readCollapseVariantsPreference)
  // Rail groups the user has folded away.
  const [collapsedGroups, setCollapsedGroups] = useState(() => new Set())
  // What every "will it fit" verdict on this page is measured against. In
  // distributed mode that is the cluster's largest node rather than the
  // controller serving the page, which is usually a GPU-less pod (see
  // modelBudget).
  const budget = modelBudget(resources)
  const totalGpuMemory = budget.totalMemory
  const hasGpu = budget.hasGpu
  // RAM that could take what the GPU cannot. Absent in a cluster reading.
  const ramAvailable = resources?.ram?.available ?? resources?.ram?.free ?? null
  const disk = diskState(resources)

  // Every listing request takes a number. Replies can arrive out of order, and
  // only the reply to the newest request is applied: an older one would put the
  // rows of an earlier search back under the term now in the box.
  const listSeq = useRef(0)
  const fetchModels = useCallback(async (params = {}) => {
    const seq = ++listSeq.current
    try {
      setLoading(true)
      const searchVal = params.search !== undefined ? params.search : search
      const filtersVal = params.filters !== undefined ? params.filters : filters
      const sortVal = params.sort !== undefined ? params.sort : sort
      const backendVal = params.backendFilter !== undefined ? params.backendFilter : backendFilter
      const collapseVal = params.collapseVariants !== undefined ? params.collapseVariants : collapseVariants
      const queryParams = {
        page: params.page || page,
        items: PAGE_SIZE,
      }
      // Omitted entirely when off rather than sent as false, so opting out asks
      // for exactly the listing every other API client gets.
      //
      // Sent alongside the term rather than instead of it. The handler matches
      // the term against every build the gallery holds either way; the collapse
      // only decides how a match is reported, and grouped, a match on a build
      // another entry offers comes back as that entry. So a search never dead
      // ends, and what "collapsed" means stays decided in one place.
      if (collapseVal) queryParams.collapse_variants = 'true'
      if (filtersVal.length > 0) queryParams.tag = filtersVal.join(',')
      if (searchVal) queryParams.term = searchVal
      if (backendVal) queryParams.backend = backendVal
      if (sortVal) {
        queryParams.sort = sortVal
        queryParams.order = params.order || order
      }
      const data = await modelsApi.list(queryParams)
      if (seq !== listSeq.current) return
      setModels(data?.models || [])
      setTotalPages(data?.totalPages || data?.total_pages || 1)
      setStats({
        total: data?.availableModels || 0,
        installed: data?.installedModels || 0,
      })
      setStatsLoaded(true)
      setAllBackends(data?.allBackends || [])
      setSourceWarnings(Array.isArray(data?.warnings) ? data.warnings : [])
      setLoadError('')
    } catch (err) {
      // Shown inline, as a banner that stays until a load works, so no toast.
      if (seq === listSeq.current) setLoadError(err.message || String(err))
    } finally {
      // A newer request is still on its way and ends the loading state itself.
      if (seq === listSeq.current) {
        loadedOnce.current = true
        setLoading(false)
      }
    }
  }, [page, search, filters, sort, order, backendFilter, collapseVariants, addToast, t])

  useEffect(() => {
    fetchModels()
  }, [page, filters, sort, order, backendFilter, collapseVariants])

  // Fetch backend→usecase mapping once on mount
  useEffect(() => {
    modelsApi.backendUsecases().then(setBackendUsecases).catch(() => {})
  }, [])

  // When backend changes, remove selected filters that aren't available
  useEffect(() => {
    if (backendFilter && backendUsecases[backendFilter]) {
      setFilters(prev => {
        const possible = backendUsecases[backendFilter]
        const filtered = prev.filter(k => k === 'multimodal' || possible.includes(k))
        return filtered.length !== prev.length ? filtered : prev
      })
    }
  }, [backendFilter, backendUsecases])

  // Re-fetch when operations change (install/delete completion)
  useEffect(() => {
    if (!loading) fetchModels()
  }, [operations.length])

  // Gallery entries only say whether a model is installed. The capabilities
  // endpoint is authoritative about what that installation can open, so the
  // Explore detail uses it for a useful primary action without duplicating
  // destructive lifecycle controls from Installed.
  useEffect(() => {
    if (activeView !== 'explore') return undefined
    let cancelled = false
    modelsApi.listCapabilities()
      .then(data => {
        if (cancelled) return
        setInstalledProfiles(Object.fromEntries(
          (data?.data || []).map(profile => [profile.id, profile])
        ))
      })
      // A background refresh should not remove an action that was already
      // resolved successfully earlier in this page session.
      .catch(() => {})
    return () => { cancelled = true }
  }, [activeView, operations.length, refreshToken])

  const debouncedFetch = useDebouncedCallback((value) => {
    setPage(1)
    // The same debounce drives the online sources: one search per pause.
    setRemoteTerm(value.trim())
    setRemoteLimit(REMOTE_PAGE_STEP)
    setSectionLimits({})
    if (remote) return
    fetchModels({ search: value, page: 1 })
  })

  // Fetch VRAM/size estimates for the loaded page, a few at a time.
  //
  // A browser allows around six connections per host, and an estimate against
  // a cold server cache takes seconds. Firing one per row took every slot, so
  // the request behind a click - the variant list, an install - waited behind a
  // queue of work the user never asked for, and the page felt frozen while the
  // list was in fact already usable. Four leaves room for the interactive
  // request to overtake.
  useEffect(() => {
    // A page open over the list has no use for the rows' figures; they are
    // filled in when the list comes back.
    if (remote || models.length === 0 || detailOpen) return
    const queue = models
      .map(m => m.name || m.id)
      .filter(id => !estimates[id])
    if (queue.length === 0) return

    let cancelled = false
    setPendingEstimates(prev => {
      const next = new Set(prev)
      queue.forEach(id => next.add(id))
      return next
    })

    const settle = (id) => setPendingEstimates(prev => {
      if (!prev.has(id)) return prev
      const next = new Set(prev)
      next.delete(id)
      return next
    })

    let cursor = 0
    const worker = async () => {
      while (!cancelled && cursor < queue.length) {
        const id = queue[cursor++]
        try {
          const est = await modelsApi.estimate(id, CONTEXT_SIZES)
          if (!cancelled && est && (est.sizeBytes || est.estimates)) {
            setEstimates(prev => ({ ...prev, [id]: est }))
            rememberSize(id, est.sizeBytes)
          }
        } catch {
          // An estimate is a nicety. The row names the model and installs it
          // either way, so a failure must not stop the queue behind it.
        }
        if (!cancelled) settle(id)
      }
    }
    Promise.all(Array.from({ length: Math.min(ESTIMATE_CONCURRENCY, queue.length) }, worker))

    return () => {
      cancelled = true
      setPendingEstimates(prev => {
        if (prev.size === 0) return prev
        const next = new Set(prev)
        queue.forEach(id => next.delete(id))
        return next
      })
    }
  }, [models, detailOpen, remote])

  const handleSearch = (value) => {
    setSearch(value)
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      if (value) next.set('q', value)
      else next.delete('q')
      if (sourceRef.current) next.set('source', sourceRef.current)
      return next
    }, { replace: true })
    debouncedFetch(value)
  }

  // Search is URL-owned. Popstate changes therefore update the controlled
  // field and refetch the gallery instead of leaving the previous term on
  // screen after Back or Forward.
  useEffect(() => {
    if (urlSearch === search) return
    setSearch(urlSearch)
    setPage(1)
    debouncedFetch(urlSearch)
    // debouncedFetch intentionally follows the URL value only. Depending on
    // the callback itself would restart this effect whenever fetch state moves.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [urlSearch])

  const toggleFilter = (key) => {
    if (key === '') { setFilters([]); setPage(1); return }
    setFilters(prev =>
      prev.includes(key) ? prev.filter(k => k !== key) : [...prev, key]
    )
    setPage(1)
  }

  const isFilterAvailable = (key) => {
    if (!backendFilter || key === '' || key === 'multimodal') return true
    const possible = backendUsecases[backendFilter]
    return !possible || possible.includes(key)
  }

  const handleSort = (col) => {
    if (sort === col) {
      setOrder(o => o === 'asc' ? 'desc' : 'asc')
    } else {
      setSort(col)
      setOrder('asc')
    }
  }

  // Fetches an entry's variant description once. Called from the two points
  // where a user actually asks to see variants: opening the split-button menu
  // and expanding the detail row. An entry that declares none never gets here,
  // so it issues no request at all.
  const loadVariants = useCallback((id) => {
    if (!id) return
    setVariantData(prev => {
      if (prev[id]) return prev
      modelsApi.variants(id)
        .then(data => setVariantData(p => ({ ...p, [id]: { loading: false, ...data } })))
        .catch(() => setVariantData(p => ({ ...p, [id]: { loading: false, variants: [] } })))
      return { ...prev, [id]: { loading: true, variants: [] } }
    })
  }, [])

  // Resolves one variant's full gallery entry, once, and only when the user
  // asks to see it.
  //
  // The listing already returns every field the detail view renders, so this
  // keeps the fields off both the listing and DescribeVariants: an expand costs
  // nothing, and a variant nobody opens costs nothing.
  //
  // The query deliberately omits collapse_variants, which is what makes it
  // reach the build itself. Grouped, the same term would answer with the entry
  // that offers this build, and the panel is being asked about the build.
  //
  // A name the listing does not return is a real outcome, not a bug to hide:
  // the gallery can be reloaded between describing the variants and asking
  // about one of them. It is recorded as an error so the panel can say so.
  const loadVariantDetail = useCallback((variantName) => {
    if (!variantName) return
    setVariantDetails(prev => {
      if (prev[variantName]) return prev
      modelsApi.list({ term: variantName, items: VARIANT_DETAIL_SEARCH_ITEMS })
        .then(data => {
          const entry = (data?.models || []).find(m => (m.name || m.id) === variantName)
          setVariantDetails(p => ({ ...p, [variantName]: entry ? { entry } : { error: true } }))
        })
        .catch(() => setVariantDetails(p => ({ ...p, [variantName]: { error: true } })))
      return { ...prev, [variantName]: { loading: true } }
    })
  }, [])

  // Fallback timers, one per model: if no operation ever shows up for a
  // request, the local flag still ends after FALLBACK_MS. Not keyed on
  // `operations`, which may not change at all in that case.
  const installTimers = useRef(new Map())
  const installingRef = useRef(installing)
  installingRef.current = installing
  useEffect(() => {
    const timers = installTimers.current
    return () => { timers.forEach(clearTimeout); timers.clear() }
  }, [])

  const handleInstall = async (modelId, variant) => {
    // A second click while the first is pending would send a second request.
    if (installingRef.current.has(modelId)) return
    const stamp = Date.now()
    const next = addFlag(installingRef.current, modelId, stamp)
    installingRef.current = next
    setInstalling(next)
    const timer = setTimeout(() => {
      installTimers.current.delete(modelId)
      setInstalling(prev => removeFlag(prev, modelId, stamp))
    }, FALLBACK_MS)
    installTimers.current.set(modelId, timer)
    try {
      await modelsApi.install(modelId, variant)
    } catch (err) {
      clearTimeout(timer)
      installTimers.current.delete(modelId)
      installingRef.current = removeFlag(installingRef.current, modelId, stamp)
      setInstalling(prev => removeFlag(prev, modelId, stamp))
      addToast(t('errors.installFailed', { message: err.message }), 'error')
    }
  }

  // A failed install leaves its operation in the list with the error on it.
  // Retrying dismisses that record first, so the row does not show the old
  // failure beside the new attempt.
  const failedOp = (modelId) => operations.find(op => op.name === modelId && op.error) || null
  // An install that would delete models, or cannot fit, asks first where no
  // heads-up is on screen.
  const installGuard = useInstallGuard(isAdmin)
  const askInstall = (modelId, variant) => installGuard.guard(modelId, () => galleryInstallSize(modelsApi, {
    name: modelId,
    variant,
    hasVariants: models.find(m => (m.name || m.id) === modelId)?.has_variants,
    estimate: estimates[modelId],
  }), () => handleInstall(modelId, variant))

  const handleRetry = async (modelId, op) => {
    if (op?.jobID) await dismissFailedOp(op.jobID)
    askInstall(modelId)
  }

  // Clear local installing flags when operations finish (success or error)
  useEffect(() => {
    if (installing.size === 0) return
    setInstalling(prev => {
      const next = new Map(prev)
      let changed = false
      for (const [modelId, timestamp] of prev) {
        const hasActiveOp = operations.some(op =>
          op.name === modelId && !op.completed && !op.error
        )
        const hasCompletedOp = operations.some(op =>
          op.name === modelId && (op.completed || op.error)
        )
        const elapsed = Date.now() - timestamp
        // Remove if operation completed, or if >5s passed with no operation ever appearing
        if (hasCompletedOp || (!hasActiveOp && elapsed > 5000)) {
          next.delete(modelId)
          changed = true
        }
      }
      return changed ? next : prev
    })
  }, [operations, installing.size])

  const isInstalling = (modelId) => {
    return installing.has(modelId) || operations.some(op =>
      op.name === modelId && !op.completed && !op.error
    )
  }

  const getOperationProgress = (modelId) => {
    const op = operations.find(o => o.name === modelId && !o.completed && !o.error)
    return op?.progress ?? 0
  }

  const fitsGpu = (vramBytes) => {
    if (!vramBytes || !totalGpuMemory) return null
    return vramBytes <= totalGpuMemory * 0.95
  }

  useEffect(() => {
    writeStored(FITS_FILTER_STORAGE_KEY, fitsFilter ? '1' : '0')
  }, [fitsFilter])

  useEffect(() => {
    writeStored(COLLAPSE_VARIANTS_STORAGE_KEY, collapseVariants ? 'on' : 'off')
  }, [collapseVariants])

  useEffect(() => {
    writeStored(DENSITY_STORAGE_KEY, density)
  }, [density])

  const { counts: facetCounts, stale: facetsStale } = useFacetCounts({
    keys: FACET_KEYS,
    term: search.trim(),
    backend: backendFilter,
    collapse: collapseVariants,
    ready: activeView === 'explore' && statsLoaded,
  })

  // --- an online source in place of the gallery ------------------------------
  // The rows of a search of Hugging Face or Pirate Face go through the same
  // table and inspector. They are keyed by provider:id, sized lazily, and
  // installed through the import route; the job id, not a name, tells which
  // row an install belongs to.
  const sourceLabel = remote ? sourceName(remote) : ''
  // Under All, with a term typed, the online sources are asked as well and
  // shown as sections under the library rows. A library chip, a use case chip
  // or a backend narrows the gallery on purpose, so the online sections stay out.
  const allOnline = activeView === 'explore' && !remote && !librarySource && filters.length === 0 && !backendFilter
  const sectionIds = remote ? [remote.id] : allOnline ? sources.map(src => src.id) : []
  const limitOf = (id) => (remote ? remoteLimit : (sectionLimits[id] ?? REMOTE_SECTION_STEP))
  const searchOf = useRemoteSearches({
    asks: sources.filter(src => sectionIds.includes(src.id)).map(src => ({
      id: src.id,
      limit: limitOf(src.id),
      filters: src.filters,
      filterValues: filterValues[src.id],
      reloadKey: `${remoteReload}:${sectionReloads[src.id] || 0}`,
    })),
    term: remoteTerm,
    ggufOnly,
    sources,
  })
  const remoteSearch = remote ? searchOf(remote.id) : { phase: 'idle', results: [], providers: [], error: '', unsupported: false, dropped: 0 }
  // With no term an online source shows its newest models. One that has no such
  // list (Pirate Face) shows a note instead.
  const noLatest = (id) => !remoteTerm && (!remoteSource(id, sources)?.latest || searchOf(id).unsupported)
  const details = useRemoteDetails()
  const installs = useRemoteInstalls({
    onDone: (key, name) => {
      setRemoteInstalled(prev => ({ ...prev, [key]: name || key }))
      setRemoteReload(n => n + 1)
      addToast(t('remote.installed', { model: key.slice(key.indexOf(':') + 1) }), 'success')
    },
  })
  const rowsOf = (id) => (sectionIds.includes(id) ? searchOf(id).results : []).map(r => remoteRow(r, {
    installedName: remoteInstalled[`${r.provider}:${r.id}`] || '',
    sourceLabel: sourceName(remoteSource(id, sources) || { id }),
    p2p: !!remoteSource(id, sources)?.p2p,
    labels: { downloads: t('remote.downloads'), seeds: count => t('remote.seeds', { count }) },
  }))
  const sectionRows = Object.fromEntries(sources.map(src => [src.id, rowsOf(src.id)]))
  const remoteRows = sources.flatMap(src => sectionRows[src.id])

  const pickSource = useCallback((id) => {
    setRemoteId(id || '')
    sourceRef.current = id || ''
    seenUrlSource.current = id || ''
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      if (id) next.set('source', id)
      else next.delete('source')
      next.delete('model')
      return next
    }, { replace: !id })
    setRemoteTerm(search.trim())
    setRemoteLimit(REMOTE_PAGE_STEP)
    if (id) setLibrarySource(null)
  }, [search, setSearchParams])

  // The inspector of an online row needs its listing; the table needs a size.
  const selectedRemote = selectedName ? remoteRows.find(r => r.name === selectedName) : null
  useEffect(() => {
    if (!selectedRemote) return
    details.requestFiles(selectedRemote.name, selectedRemote.uri)
    details.requestEstimate(selectedRemote.name, selectedRemote.uri, CONTEXT_SIZES)
  // details' callbacks are stable; the key is what changes.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedRemote?.name])

  const onRowVisible = useCallback((key) => {
    const row = remoteRows.find(r => r.name === key)
    if (row) details.requestEstimate(key, row.uri, CONTEXT_SIZES)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [remoteRows.map(r => r.name).join('\n')])

  const chosenFileOf = (key) => chosenFiles[key] || defaultVariantFile(details.files[key]?.data)

  const installRemote = useCallback(async (key, { ask = true } = {}) => {
    const row = remoteRows.find(r => r.name === key)
    if (!row) return
    const listing = details.files[key]?.data || await details.requestFiles(key, row.uri)
    if (!listing) {
      addToast(t('remote.files.failed.title'), 'error')
      return
    }
    const block = installBlock(row, listing)
    if (block) {
      addToast(t(`remote.${block}`), 'error')
      return
    }
    const file = chosenFiles[key] || defaultVariantFile(listing)
    const start = () => installs.start(row, listing, file)
    if (ask) await installGuard.guard(key, remoteInstallSize(listing, file), start)
    else await start()
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [remoteRows.map(r => r.name).join('\n'), details.files, chosenFiles, installs.start, installGuard.guard])

  const remoteJob = (key) => installs.jobs[key]
  const remoteFailedOp = (key) => {
    const job = remoteJob(key)
    if (job?.state !== 'failed') return null
    return { error: job.ambiguous ? t('remote.ambiguous') : (job.error || t('remote.files.failed.title')), jobID: '', limit: job.storageLimit }
  }

  // The gallery field of a row is the library it comes from.
  const fitsOnline = row => !fitsFilter || remoteFitsVisible(details.estimates[row.name], contextSize, budget, ramAvailable)
  const visibleModels = remote
    ? remoteRows.filter(fitsOnline)
    : filterRowsBySource(models, librarySource).filter((model) => {
      if (!fitsFilter) return true
      const name = model.name || model.id
      const vramBytes = estimates[name]?.estimates?.[String(contextSize)]?.vramBytes
      const fit = fitsGpu(vramBytes)
      // Keep models visible while estimate is still loading; hide only explicit non-fits.
      return fit !== false
    })

  // The online rows under All, in the order of their sections.
  const onlineModels = remote ? [] : remoteRows.filter(fitsOnline)
  const selectedModel = selectedName
    ? visibleModels.find(m => (m.name || m.id) === selectedName) || onlineModels.find(m => m.name === selectedName) || null
    : null
  const selRemote = !!selectedModel?.remote

  const toggleGroup = useCallback((id) => {
    setCollapsedGroups(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }, [])

  const selectModel = useCallback((name, { replace } = {}) => {
    setSearchParams(prev => {
      const next = new URLSearchParams(prev)
      if (name) next.set('model', name)
      else next.delete('model')
      if (sourceRef.current) next.set('source', sourceRef.current)
      return next
    // Returning to the shelves replaces the entry rather than pushing one, so
    // Back leaves the gallery instead of bouncing between the two pane states.
    // So does moving with the arrow keys: a held key must not fill the history.
    }, { replace: !name || !!replace })
    setExpandedFiles(false)
  }, [setSearchParams])

  const setInstalledQuery = useCallback(value => {
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      // `all` is a valid search term. Only an empty string clears q.
      if (value) next.set('q', value)
      else next.delete('q')
      return next
    }, { replace: true })
  }, [setSearchParams])

  const setInstalledState = useCallback(value => {
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      // State alone reserves `all` as its default sentinel. q and model may
      // both name a literal installed model called "all".
      if (value && value !== 'all') next.set('state', value)
      else next.delete('state')
      return next
    })
  }, [setSearchParams])

  // One update for both, not two in a row: each call reads the URL as it was
  // when the page rendered, so the second would put back what the first removed.
  const clearInstalledFilters = useCallback(() => {
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      next.delete('q')
      next.delete('state')
      return next
    })
  }, [setSearchParams])

  // The detail pane lists variants, so opening a model is the ask that pays for
  // the describe call. loadVariants is idempotent per name.
  useEffect(() => {
    if (selectedModel?.has_variants) loadVariants(selectedName)
  }, [selectedName, selectedModel, loadVariants])

  // Removal from the cleanup sheet. The delete itself is the call the row menu
  // uses; this hook only adds the wait before it (see useModelRemoval).
  const removal = useModelRemoval({
    deleteModel: id => deleteAndWatch(id, { remove: modelsApi.deleteByName, getStatus: modelsApi.getJobStatus }),
    loadRunning: async () => {
      const ids = new Set()
      try {
        const info = await systemApi.info()
        for (const m of Array.isArray(info?.loaded_models) ? info.loaded_models : []) ids.add(m.id)
      } catch { /* see useModelRemoval */ }
      try {
        const caps = await modelsApi.listCapabilities()
        for (const m of caps?.data || []) if (!m.disabled && m.loaded_on?.length > 0) ids.add(m.id)
      } catch { /* see useModelRemoval */ }
      return ids
    },
    onSettled: ({ removed, queued = [], failed, skipped }) => {
      setRefreshToken(n => n + 1)
      if (removed.length > 0) addToast(t('cleanup.toasts.removed', { count: removed.length }), 'success')
      if (queued.length > 0) addToast(t('cleanup.toasts.queued', { count: queued.length, models: queued.join(', ') }), 'info')
      for (const f of failed) addToast(t('cleanup.toasts.failed', { model: f.id, message: f.message }), 'error')
      if (skipped.length > 0) addToast(t('cleanup.toasts.skipped', { models: skipped.join(', ') }), 'warning')
    },
    onAbandoned: ids => addToast(t('cleanup.toasts.abandoned', { count: ids.length }), 'info'),
  })
  const hiddenIds = new Set(removal.pending?.ids || [])
  const pendingFree = removal.pending ? removal.pending.items.reduce((sum, item) => sum + (item.size || 0), 0) : 0

  // --- a model's own page ----------------------------------------------------
  const hostRef = useRef(null)
  const savedScroll = useRef(null)
  const lastOpened = useRef(null)

  // The scroll offsets of the list and its table, taken before the page hides
  // them: a hidden element forgets where it was scrolled to.
  const rememberScroll = useCallback(() => {
    const root = hostRef.current
    if (!root) return
    savedScroll.current = Array.from(root.querySelectorAll('.models-page, .ledger-wrap')).map(el => [el, el.scrollTop])
  }, [])

  const openPage = useCallback((name) => {
    // An online result has no page of its own.
    if (!name || remote || parseRemoteKey(name, sources)) return
    rememberScroll()
    lastOpened.current = name
    navigate(modelPath(name), { state: { from: location.pathname + location.search } })
  }, [navigate, location.pathname, location.search, rememberScroll, remote])

  // On a phone there is no inspector beside the table, so a tap on a row goes
  // straight to the page. Arrow keys still move the selection.
  const rowSelect = useCallback((name, options) => {
    const phone = typeof window !== 'undefined' && window.matchMedia?.('(max-width: 640px)').matches
    if (name && phone && !remote && !parseRemoteKey(name, sources) && !options?.replace) openPage(name)
    else selectModel(name, options)
  }, [openPage, selectModel, remote])

  useLayoutEffect(() => {
    if (detailOpen) return
    if (savedScroll.current) {
      for (const [el, top] of savedScroll.current) el.scrollTop = top
      savedScroll.current = null
    }
    const name = lastOpened.current
    if (!name) return
    lastOpened.current = null
    const frame = window.requestAnimationFrame(() => {
      hostRef.current?.querySelector(`[data-entity="${CSS.escape(name)}"] [data-row-open]`)?.focus({ preventScroll: true })
    })
    return () => window.cancelAnimationFrame(frame)
  }, [detailOpen])

  useLedgerKeys({
    enabled: !detailOpen,
    searchRef,
    onToggleDensity: () => setDensity(d => (d === 'compact' ? 'comfortable' : 'compact')),
    hasSelection: !!selectedName,
    onClose: () => selectModel(null),
    onOpen: () => openPage(selectedName),
    onHelp: () => setShortcutsOpen(true),
  })

  // The list, and over it, when one is open, a model's page.
  const withDetail = (list) => (
    <>
      <div className="models-host" hidden={detailOpen} ref={hostRef}>{list}</div>
      {detailOpen && (
        <Suspense fallback={null}>
          <Outlet context={{ addToast }} />
        </Suspense>
      )}
    </>
  )

  const remotesState = useRemotes({ enabled: isAdmin })
  const [connectOpen, setConnectOpen] = useState(false)
  const goToView = useCallback((view, extra = {}) => {
    setSearchParams(previous => {
      const next = new URLSearchParams(previous)
      next.set('view', view)
      next.delete('model')
      next.delete('q')
      if (extra.state) next.set('state', extra.state)
      else next.delete('state')
      return next
    })
  }, [setSearchParams])
  const afterConnect = (result) => {
    const { name, created, skipped } = doneMessageParts(result)
    addToast(t('remotes.toastDone', { name, count: created }), 'success')
    // A toast has no room for a list: the count and the first ids. The reasons
    // are in the Remotes tab.
    if (skipped.length > 0) addToast(`${t('remotes.toastSkipped', { count: skipped.length })} ${idsText(skipped)}`, 'warning')
    setConnectOpen(false)
    setRefreshToken(n => n + 1)
    remotesState.refetch()
    goToView('remotes')
  }
  const connectSheet = connectOpen && (
    <SideSheet
      title={t('remotes.sheetTitle')}
      description={t('remotes.sheetDescription')}
      labelId="connect-remote-title"
      testId="connect-remote-sheet"
      wide
      onClose={() => setConnectOpen(false)}
    >
      <Suspense fallback={null}>
        <ConnectRemote onDone={afterConnect} />
      </Suspense>
    </SideSheet>
  )

  // What "Your host" says under the chip: the GPU (or that there is none) and
  // the memory. A cluster reading names the node the fit is measured on.
  const hostFacts = []
  if (budget.scope === 'cluster' && totalGpuMemory > 0) {
    hostFacts.push({
      key: 'gpu',
      label: t('host.gpu'),
      value: t(budget.nodeCount > 1 ? 'host.cluster' : 'host.node', { memory: formatBytes(totalGpuMemory), node: budget.nodeName, nodes: budget.nodeCount }),
    })
  } else {
    hostFacts.push({ key: 'gpu', label: t('host.gpu'), value: hasGpu && totalGpuMemory > 0 ? t('ledger.hostOnly.gpu', { memory: formatBytes(totalGpuMemory) }) : t('host.noGpu') })
  }
  // A cluster reading measures fit on a worker; the controller's own RAM
  // would read as the budget, so it is left out.
  if (budget.scope !== 'cluster' && resources?.ram?.total > 0) {
    hostFacts.push({ key: 'memory', label: t('host.memory'), value: t('host.ramValue', { free: formatBytes(ramAvailable ?? 0), total: formatBytes(resources.ram.total) }) })
  }
  const hostSummary = totalGpuMemory > 0
    ? t(hasGpu ? 'ledger.hostOnly.gpu' : 'host.memoryShort', { memory: formatBytes(totalGpuMemory) })
    : ''

  // One "Add model" menu: write a configuration, import a model, or (for an
  // administrator) connect a remote. On a phone it is a "+" button.
  const addItems = [
    {
      key: 'write',
      icon: 'file-code',
      label: t('add.writeLabel'),
      description: t('add.writeDescription'),
      testId: 'models-add-write',
      onClick: () => navigate('/app/model-editor', { state: fromState(location, t('models')) }),
    },
    {
      key: 'import',
      icon: 'upload',
      label: t('add.importLabel'),
      description: t('add.importDescription'),
      testId: 'models-add-import',
      onClick: () => navigate('/app/import-model'),
    },
    {
      key: 'simulate',
      icon: 'flask',
      label: t('add.simulateLabel'),
      description: t('add.simulateDescription'),
      testId: 'models-add-simulate',
      hidden: !isAdmin,
      onClick: () => navigate('/app/gallery-simulator'),
    },
    {
      key: 'remote',
      icon: 'plug',
      label: t('remotes.connectButton'),
      description: t('add.remoteDescription'),
      testId: 'models-connect-remote',
      hidden: !isAdmin || remotesState.unsupported,
      onClick: () => setConnectOpen(true),
    },
  ]

  // The header: the title with the view switcher beside it, then the host
  // chip and the one add menu. `hostExtra` goes under the host facts.
  const pageHead = (hostExtra = null) => (
    <>
      <PageHeader
        className="models-head"
        title={t('lifecycle.title')}
        description={t('lifecycle.supporting')}
        titleAside={(
          <ModelsTabs
            activeView={activeView}
            searchParams={searchParams}
            installedCount={statsLoaded ? stats.installed : 0}
            remotesCount={remotesState.remotes.length}
            showRemotes={isAdmin && !remotesState.unsupported}
            t={t}
          />
        )}
        actions={(
          <div className="models-bar__actions">
            <DiskStrip disk={disk} facts={hostFacts} summary={hostSummary} onCleanup={() => setSheetOpen(true)}>
              {hostExtra}
            </DiskStrip>
            <ActionMenu
              items={addItems}
              label={phone ? undefined : t('actions.addModel')}
              icon="plus"
              buttonVariant="primary"
              buttonIcon="plus"
              buttonIconOnly={phone}
              buttonTestId="models-add-menu"
              triggerLabel={phone ? t('actions.addModel') : undefined}
              ariaLabel={t('add.menuLabel')}
              align="end"
            />
          </div>
        )}
      />
      {connectSheet}
    </>
  )

  const overlays = (
    <>
      <InstallGuardDialog pending={installGuard.pending} onClose={installGuard.close} />
      <CleanupSheet
        open={sheetOpen}
        onClose={() => setSheetOpen(false)}
        disk={disk}
        hiddenIds={hiddenIds}
        removalPending={!!removal.pending}
        refreshToken={refreshToken}
        onRemove={items => removal.start(items)}
      />
      {removal.pending && (
        <HomeUndoToast
          key={removal.pending.ids.join('|')}
          testId="removal-undo-toast"
          message={removal.pending.phase === 'removing'
            ? t('cleanup.toasts.removing', { count: removal.pending.ids.length })
            : t('cleanup.toasts.undoMessage', {
              count: removal.pending.ids.length,
              amount: pendingFree > 0 ? gbLabel(pendingFree) : '',
              seconds: Math.round(UNDO_MS / 1000),
            })}
          undoLabel={t('cleanup.undo')}
          dismissible={false}
          duration={UNDO_MS}
          onUndo={removal.undo}
          onExpire={removal.commit}
        />
      )}
    </>
  )

  if (activeView === 'remotes') {
    return withDetail(
      <div className="page page--wide page--app models-page">
        {pageHead(null)}
        <Suspense fallback={null}>
          <RemotesView
            state={remotesState}
            addToast={addToast}
            onConnect={() => setConnectOpen(true)}
            onChanged={() => setRefreshToken(n => n + 1)}
            onViewInstalled={() => goToView('installed', { state: 'remote' })}
          />
        </Suspense>
        {overlays}
      </div>,
    )
  }

  if (activeView === 'installed') {
    return withDetail(
      <div className="page page--wide page--app models-page">
        {pageHead(null)}
        <InstalledModels
          addToast={addToast}
          query={urlSearch}
          state={installedState}
          selectedName={selectedName}
          onQueryChange={setInstalledQuery}
          onStateChange={setInstalledState}
          onClearFilters={clearInstalledFilters}
          onSelect={rowSelect}
          onOpen={openPage}
          hiddenIds={hiddenIds}
          refreshToken={refreshToken}
          density={density}
          onDensity={setDensity}
          searchRef={searchRef}
          remotes={remotesState.remotes}
          phone={phone}
          shortcuts={<ShortcutsHelp open={shortcutsOpen} onOpenChange={setShortcutsOpen} explore={false} />}
        />
        {overlays}
      </div>,
    )
  }

  const activeFilterCount = filters.length + (backendFilter ? 1 : 0) + (fitsFilter ? 1 : 0) + (collapseVariants ? 0 : 1)
  const clearFilters = () => {
    setFilters([])
    setBackendFilter('')
    setFitsFilter(false)
    setCollapseVariants(COLLAPSE_VARIANTS_DEFAULT)
    setPage(1)
  }

  // What an online source shows in place of the table when it has no rows.
  const remoteBusy = remote && remoteSearch.phase === 'loading'
  const remoteFailed = remote && remoteSearch.phase === 'failed'
  let remoteEmpty = null
  if (remote && visibleModels.length === 0 && !remoteBusy) {
    if (noLatest(remote.id)) {
      remoteEmpty = (
        <EmptyState
          variant="first-run"
          icon="search"
          title={t('remote.hint.title', { source: sourceLabel })}
          body={t('remote.noLatest', { source: sourceLabel })}
          testId="remote-hint"
        />
      )
    } else if (remoteFailed) {
      remoteEmpty = (
        <EmptyState
          variant="unavailable"
          icon="cloud"
          title={t('remote.failed.title', { source: sourceLabel })}
          body={remoteSearch.error || t('remote.failed.text')}
          testId="remote-unavailable"
          actions={<>
            <Button variant="secondary" size="sm" icon="refresh" onClick={() => setRemoteReload(n => n + 1)}>
            {t('ledger.retry')}
            </Button>
          </>}
        />
      )
    } else {
      remoteEmpty = (
        <EmptyState
          variant="first-run"
          icon="search"
          title={t('remote.none.title', { source: sourceLabel })}
          body={remoteRows.length > 0 ? t('remote.none.fits') : ggufOnly ? t('remote.none.gguf') : t('remote.none.text')}
          testId="remote-empty"
        />
      )
    }
  }

  const contextIndex = CONTEXT_SIZES.indexOf(contextSize)
  const contextLabel = CONTEXT_LABELS[contextIndex]

  // The inspector's view of the selected online row, from what its listing and
  // its estimate have said so far.
  let remoteDetail = {}
  if (selRemote) {
    const key = selectedModel.name
    const listing = details.files[key]
    const fd = listing?.data
    const est = details.estimates[key]
    const file = chosenFileOf(key)
    remoteDetail = {
      model: {
        ...selectedModel,
        description: fd?.description || '',
        backend: fd?.backend || selectedModel.backend,
        license: fd?.license || selectedModel.license,
        tags: fd?.tags ? fd.tags.filter(tag => !tag.includes(':')).slice(0, 12) : selectedModel.tags,
      },
      estimate: est && !est.error ? estimateOfVariant(est, file) : undefined,
      variantData: listing?.loading
        ? { loading: true, variants: [] }
        : remoteVariantData(fd, est, {
          contextSize, budget, ramAvailable, backend: fd?.backend,
          labels: { fits: t('remote.fits'), spill: t('remote.spill'), over: t('remote.over') },
        }),
      variantChoice: (fd?.variants || []).length > 0
        ? { chosen: file, onChoose: f => setChosenFiles(prev => ({ ...prev, [key]: f })) }
        : undefined,
    }
  }
  // Under All: one section per online source, each with its own state.
  const remoteOps = {
    estimates: details.estimates,
    pending: details.pending,
    isInstalling: name => ['starting', 'running'].includes(remoteJob(name)?.state),
    progressOf: name => remoteJob(name)?.progress ?? 0,
    failedOp: remoteFailedOp,
    onInstall: installRemote,
    onRetry: name => { installs.clear(name); installRemote(name) },
  }
  const onlineSections = remote ? [] : sectionIds.map(id => {
    const src = remoteSource(id, sources)
    const st = searchOf(id)
    const label = sourceName(src)
    const rows = sectionRows[id].filter(fitsOnline)
    const loading = st.phase === 'loading'
    return {
      id,
      heading: { label: t(remoteTerm ? 'remote.heading' : 'remote.latestHeading', { source: label }), icon: 'cloud', tag: src.p2p ? t('remote.p2p') : '' },
      models: rows,
      loading,
      error: st.phase === 'failed' ? { text: `${t('remote.failed.title', { source: label })}: ${st.error || t('remote.failed.text')}` } : null,
      onRetry: () => setSectionReloads(prev => ({ ...prev, [id]: (prev[id] || 0) + 1 })),
      empty: noLatest(id) ? t('remote.noLatest', { source: label }) : st.phase === 'done' ? t('remote.none.title', { source: label }) : '',
      more: canLoadMore(st.results, limitOf(id))
        ? { busy: loading, onMore: () => setSectionLimits(prev => ({ ...prev, [id]: nextLimit(prev[id] ?? REMOTE_SECTION_STEP, REMOTE_SECTION_STEP) })) }
        : null,
    }
  })
  // The gallery can come back empty while an online section still loads, failed,
  // or holds rows. That is one results view, not an empty page with a table
  // under it, so the empty state waits until every source has nothing to show.
  // While a term is typed under All the list is one mix of gallery and online
  // rows, so the counters add the online rows the list shows to the gallery
  // matches. Rows still loading are not counted yet; the count only grows.
  const mixedList = allOnline && !!search.trim()
  const onlineShown = mixedList ? onlineSections.reduce((sum, sec) => sum + sec.models.length, 0) : 0
  const onlineLoading = mixedList && onlineSections.some(sec => sec.loading)
  const allFacetCounts = mixedList && typeof facetCounts[''] === 'number'
    ? { ...facetCounts, '': facetCounts[''] + onlineShown }
    : facetCounts
  const onlineHasContent = onlineSections.some(sec => sec.loading || sec.error || sec.models.length > 0)
  const filtersActive = !!(search || filters.length > 0 || backendFilter || fitsFilter || !collapseVariants)
  const firstLoad = loading && !loadedOnce.current
  const galleryEmpty = statsLoaded && stats.total === 0 && !filtersActive && !loadError
  const basis = totalGpuMemory <= 0
    ? null
    : budget.scope === 'cluster'
      ? t('ledger.basis.cluster', { memory: formatBytes(totalGpuMemory), node: budget.nodeName })
      : hasGpu
        ? t('ledger.basis.gpu', { memory: formatBytes(totalGpuMemory) })
        : t('ledger.basis.ram', { memory: formatBytes(totalGpuMemory) })

  // The library menu: All, each library that is on, each online source, and
  // the panels that manage them. A library and an online source are one
  // choice: picking either drops the other.
  const enabledLibraries = libraries.filter(src => sourceState(src) === 'enabled')
  const showSourcesItem = installedSources.length > 1 || missingSources.length > 0 || sources.length === 0
  const libraryItems = [
    {
      key: 'all',
      label: ta('catalog.allLibraries'),
      checked: !remote && !librarySource,
      testId: 'library-all',
      onClick: () => { if (remote) pickSource(null); setLibrarySource(null) },
    },
    ...enabledLibraries.map(src => ({
      key: `lib-${src.id}`,
      label: src.name,
      checked: !remote && librarySource?.id === src.id,
      testId: `library-${src.id}`,
      onClick: () => { if (remote) pickSource(null); setLibrarySource(src) },
    })),
    ...sources.map(src => ({
      key: `src-${src.id}`,
      label: sourceName(src),
      description: src.p2p ? t('toolbar.p2pSource') : undefined,
      checked: remote?.id === src.id,
      testId: `source-chip-${src.id}`,
      onClick: () => pickSource(remote?.id === src.id ? null : src.id),
    })),
    { divider: true },
    { key: 'manage', icon: 'store', label: ta('libraries.manage'), testId: 'manage-libraries', onClick: () => setLibrariesOpen(true) },
    { key: 'sources', icon: 'cloud', label: t('remote.sourcesButton'), testId: 'model-sources-open', hidden: !showSourcesItem, onClick: () => setSourcesOpen(true) },
  ]
  const libraryLabel = remote ? sourceName(remote) : librarySource ? librarySource.name : ta('catalog.allLibraries')
  const libraryMenu = (
    <ActionMenu
      items={libraryItems}
      label={libraryLabel}
      buttonIcon={remote ? 'cloud' : 'store'}
      buttonTestId="models-library-menu"
      ariaLabel={ta('catalog.libraries')}
    />
  )

  // The chips of the filters in force, each with its own way out.
  const filterChips = [
    ...filters.map(key => {
      const facet = FILTERS.find(f => f.key === key)
      return { key: `facet-${key}`, label: facet ? t(facet.labelKey) : key, onRemove: () => toggleFilter(key) }
    }),
    ...(backendFilter ? [{ key: 'backend', label: t('toolbar.backendChip', { name: backendFilter }), onRemove: () => { setBackendFilter(''); setPage(1) } }] : []),
    ...(fitsFilter ? [{ key: 'fits', label: hasGpu ? t('filters.fitsGpu') : t('filters.fitsMemory'), onRemove: () => setFitsFilter(false) }] : []),
    ...(!collapseVariants && !remote ? [{ key: 'builds', label: t('toolbar.everyBuild'), onRemove: () => { setCollapseVariants(true); setPage(1) } }] : []),
  ]
  const basisShort = totalGpuMemory <= 0
    ? null
    : budget.scope === 'cluster'
      ? t('toolbar.basisCluster', { memory: formatBytes(totalGpuMemory), node: budget.nodeName })
      : t(hasGpu ? 'toolbar.basisGpu' : 'toolbar.basisRam', { memory: formatBytes(totalGpuMemory) })
  const countLine = (remote || statsLoaded) && (
    remote
      ? <span className="models-active__count" data-testid="remote-count">{t('remote.resultCount', { count: visibleModels.length })}{remoteSearch.dropped > 0 && <> · <span data-testid="remote-dropped">{t('remote.dropped', { count: remoteSearch.dropped })}</span></>}</span>
      : <span className="models-active__count" data-testid="models-count">{t('rail.showingCount', { shown: visibleModels.length + onlineShown, total: stats.total + onlineShown })}</span>
  )
  const contextSlider = (
    <ContextSlider index={contextIndex} labels={CONTEXT_LABELS} onChange={i => setContextSize(CONTEXT_SIZES[i])} inline={phone} />
  )

  // What the Filters button opens. The backend first: picking one disables
  // the use cases it cannot serve (isFilterAvailable), and at the top its
  // list has the room of the whole popover to open into. Then the switches,
  // which decide how many rows the use cases refine over, then the use cases. On a phone the library and the context length are
  // here too, since the toolbar has room only for the search.
  const filterBody = (
    <>
      {phone && (
        <div className="models-filter-pop__section models-filter-pop__section--phone">
          {libraryMenu}
          {contextSlider}
        </div>
      )}
      {!remote && allBackends.length > 0 && (
        <div className="models-filter-pop__section models-filters__backend">
          <h3 className="models-filter-pop__legend">{t('toolbar.backend')}</h3>
          <SearchableSelect
            value={backendFilter}
            onChange={(v) => { setBackendFilter(v); setPage(1) }}
            options={allBackends}
            variant="chip"
            placeholder={t('filters.allBackends')}
            allOption={t('filters.allBackends')}
            searchPlaceholder={t('filters.searchBackends')}
          />
        </div>
      )}
      <div className="models-filter-pop__section models-filters__refine ledger-refine" data-testid="models-filters-refine">
        {/* Turning it off is the only way to page through every build the
            gallery holds; searching reaches a specific one but cannot
            enumerate them. */}
        {!remote && (
          <label className="filter-bar-group__toggle" data-testid="models-collapse-variants">
            <Switch
              checked={collapseVariants}
              label={t('filters.collapseVariants')}
              onChange={(v) => { setCollapseVariants(v); setPage(1) }}
            />
            <span>{t('filters.collapseVariants')}</span>
          </label>
        )}
        {sectionIds.length > 0 && (
          <label className="filter-bar-group__toggle" data-testid="remote-gguf-only">
            <Switch checked={ggufOnly} label={t('remote.ggufOnly')} onChange={(v) => { setGgufOnly(v); setRemoteLimit(REMOTE_PAGE_STEP); setSectionLimits({}) }} />
            <span>{t('remote.ggufOnly')}</span>
          </label>
        )}
        {totalGpuMemory > 0 && (
          <label className="filter-bar-group__toggle">
            <Switch checked={fitsFilter} label={hasGpu ? t('filters.fitsGpu') : t('filters.fitsMemory')} onChange={setFitsFilter} />
            <span>{hasGpu ? t('filters.fitsGpu') : t('filters.fitsMemory')}</span>
          </label>
        )}
        {sectionIds.length > 0 && (
          <SourceFilters
            sources={sources.filter(src => sectionIds.includes(src.id) && src.filters.length > 0)}
            values={filterValues}
            lang={lang}
            showSource={!remote}
            onChange={(sourceId, id, v) => {
              setFilterValues(prev => ({ ...prev, [sourceId]: { ...prev[sourceId], [id]: v } }))
              setRemoteLimit(REMOTE_PAGE_STEP)
              setSectionLimits({})
            }}
          />
        )}
      </div>
      {!remote && (
        <div className="models-filter-pop__section">
          <h3 className="models-filter-pop__legend">{t('toolbar.useCases')}</h3>
          <FacetBar
            facets={FILTERS}
            active={filters}
            counts={allFacetCounts}
            stale={facetsStale || onlineLoading}
            isAvailable={isFilterAvailable}
            onToggle={toggleFilter}
            t={t}
            ariaLabel={t('filters.useCaseLabel')}
          />
        </div>
      )}
      {phone && (
        <div className="models-filter-pop__section models-filter-pop__section--row">
          <span className="models-filter-pop__legend">{t('ledger.density.label')}</span>
          <DensityToggle density={density} onChange={setDensity} />
        </div>
      )}
    </>
  )

  return withDetail(
    <div className="page page--wide page--app models-page">
      {pageHead(!galleryEmpty && <RecommendedModels addToast={addToast} installedCount={statsLoaded ? stats.installed : 0} />)}

      <KindLibraries
        kind="model"
        bare
        onSources={setLibraries}
        onSelect={setLibrarySource}
        onChanged={() => setRefreshToken(n => n + 1)}
        panelOpen={librariesOpen}
        onPanelOpen={setLibrariesOpen}
      />
      {(missingSources.length > 0 || (searchSources.overview && sources.length === 0)) && (
        <p className="source-hint" data-testid="source-hint">
          {sources.length === 0 ? t('remote.noSources') : t('remote.missingHint', { sources: missingSources.map(id => t(`remote.sources.${id}`, { defaultValue: id })).join(', ') })}
          {' '}
          {sources.length === 0
            ? <Button variant="ghost" size="sm" onClick={() => setSourcesOpen(true)}>{t('remote.sourcesButton')}</Button>
            : <Link to="/addons">{t('remote.missingInstall')}</Link>}
        </p>
      )}
      {sourcesOpen && (
        <SourcesPanel
          sources={installedSources}
          enabled={searchSources.overview?.enabled || ['huggingface']}
          missing={missingSources}
          busy={searchSources.busy}
          error={sourcesError}
          lang={lang}
          t={t}
          onClose={() => setSourcesOpen(false)}
          onToggle={async (id, on) => {
            const now = searchSources.overview?.enabled || ['huggingface']
            const next = nextEnabled(now, id, on)
            const err = await searchSources.setEnabled(next)
            setSourcesError(!!err)
            if (!err && !on && remoteId === id) pickSource(null)
          }}
        />
      )}

      {/* One toolbar row: the library, the search, the context length the
          estimates are computed at, the Filters button and the density. */}
      <div className="ledger-controls models-toolbar" data-testid="models-toolbar">
        {!phone && libraryMenu}
        <div className="dk-input-icon ledger-search" data-testid="models-search-wrap">
          <Icon name="search" className="dk-icon" />
          <input
            ref={searchRef}
            className="dk-input"
            data-testid="models-search"
            type="text"
            placeholder={remote ? t('remote.placeholder', { source: sourceLabel }) : t('search.placeholder')}
            aria-label={remote ? t('remote.placeholder', { source: sourceLabel }) : t('search.placeholder')}
            aria-keyshortcuts="/"
            value={search}
            onChange={(e) => handleSearch(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Escape') e.currentTarget.blur() }}
          />
          <kbd className="dk-kbd ledger-search__key" aria-hidden="true">/</kbd>
        </div>
        {!phone && <ContextControl index={contextIndex} labels={CONTEXT_LABELS} onChange={i => setContextSize(CONTEXT_SIZES[i])} basis={basis} />}
        <FiltersControl count={activeFilterCount} phone={phone} onClear={clearFilters}>
          {filterBody}
        </FiltersControl>
        {!phone && <DensityToggle density={density} onChange={setDensity} />}
      </div>
      <ActiveFilters
        chips={filterChips}
        onClear={clearFilters}
        lead={countLine}
        basis={basisShort ? { short: basisShort, full: basis } : null}
      />

      {remote && remoteFailed && visibleModels.length > 0 && (
        <Callout
          tone="warn"
          testId="remote-stale"
          className="ledger-callout"
          title={t('remote.failed.title', { source: sourceLabel })}
          actions={<Button size="sm" icon="refresh" onClick={() => setRemoteReload(n => n + 1)}>{t('ledger.retry')}</Button>}
        >
          {t('remote.failed.stale', { message: remoteSearch.error })}
        </Callout>
      )}

      {!remote && sourceWarnings.length > 0 && (
        <Callout tone="warn" role="status" testId="gallery-warnings" className="ledger-callout">
          {sourceWarnings.map(w => tc('galleryWarnings.unreadable', { source: w.source })).join(' · ')}
        </Callout>
      )}

      {!remote && loadError && (
        <Callout
          tone="error"
          role="alert"
          testId="gallery-error"
          className="ledger-callout"
          title={t('ledger.offline.title')}
          actions={<Button size="sm" icon="refresh" onClick={() => fetchModels()}>{t('ledger.retry')}</Button>}
        >
          {models.length > 0 ? t('ledger.offline.stale', { message: loadError }) : t('ledger.offline.empty', { message: loadError })}
        </Callout>
      )}

      {/* The gallery, as a table to scan, and the inspector beside it once a
          model is picked. With nothing picked the table has the width. Below
          the breakpoint the two cannot both survive, so a selected model means
          the inspector is the page. */}
      <div className={`ledger${selectedModel ? ' ledger--detail' : ' ledger--solo'}`} data-testid="discover">
        <div className="ledger__table-col">
          {remote && remoteEmpty ? remoteEmpty : (
          <>
          {!remote && !firstLoad && visibleModels.length === 0 && !onlineHasContent && (
            loadError ? (
              // The list could not be fetched, which is not the same as an empty
              // gallery. The banner above holds the reason and the way out.
              <EmptyState
                variant="unavailable"
                icon="cloud"
                title={t('ledger.offline.emptyTitle')}
                body={t('ledger.offline.emptyText')}
                testId="gallery-unavailable"
              />
            ) : (
            <EmptyState
              variant="no-results"
              icon="search"
              title={t('empty.title')}
              body={librarySource ? t('empty.library', { name: librarySource.name }) : filtersActive ? t('empty.withFilters') : t('empty.noFilters')}
              testId="gallery-empty"
              actions={filtersActive && (
                <Button variant="secondary" size="sm" icon="close" onClick={() => { handleSearch(''); setFilters([]); setBackendFilter(''); setFitsFilter(false); setCollapseVariants(COLLAPSE_VARIANTS_DEFAULT); setPage(1) }}>
                  {t('search.clearFilters')}
                </Button>
              )}
            >
              {/* Only the fits filter can leave the collapse to blame. The term,
                  the chips and the backend are applied server-side over every build
                  the gallery holds, and a match there is always reported as some
                  row, so those three can no longer come back empty on account of
                  the collapse. Fits runs here in the browser, after the server
                  substituted a matching build for the entry that offers it, and
                  judges that entry's own size: the build that fits can still be
                  filtered out along with a parent that does not. */}
              {collapseVariants && fitsFilter && (
                <p className="ui-empty__body" data-testid="gallery-empty-hint">{t('empty.collapsedVariantsHint')}</p>
              )}
            </EmptyState>
            )
          )}
          {(remote || firstLoad || visibleModels.length > 0 || onlineHasContent) && (
            <ExploreTable
              models={visibleModels}
              loading={remote ? remoteBusy : firstLoad}
              // Grouped while browsing, flat while searching: once a term is
              // typed the buckets stand between the reader and the answer. An
              // online source is always a flat list under its own heading.
              grouped={!remote && !search.trim()}
              heading={remote ? { label: t(remoteTerm ? 'remote.heading' : 'remote.latestHeading', { source: sourceLabel }), icon: 'cloud', tag: remote.p2p ? t('remote.p2p') : '' } : undefined}
              onRowVisible={sectionIds.length > 0 ? onRowVisible : undefined}
              sections={remote ? undefined : onlineSections}
              mixed={!remote && !!search.trim()}
              remoteOps={remote ? undefined : remoteOps}
              collapsedGroups={collapsedGroups}
              onToggleGroup={toggleGroup}
              selectedName={selectedName}
              onSelect={rowSelect}
              onOpen={remote ? undefined : openPage}
              onInstall={remote ? installRemote : askInstall}
              onRetry={remote ? (name => { installs.clear(name); installRemote(name) }) : handleRetry}
              estimates={remote ? details.estimates : estimates}
              pendingEstimates={remote ? details.pending : pendingEstimates}
              contextSize={contextSize}
              contextLabel={contextLabel}
              budget={budget}
              ramAvailable={ramAvailable}
              isInstalling={remote ? (name => ['starting', 'running'].includes(remoteJob(name)?.state)) : isInstalling}
              progressOf={remote ? (name => remoteJob(name)?.progress ?? 0) : getOperationProgress}
              failedOp={remote ? remoteFailedOp : failedOp}
              sort={sort}
              order={order}
              onSort={remote ? undefined : handleSort}
              density={density}
              t={t}
            />
          )}
          </>
          )}

          {remote && !remoteEmpty && canLoadMore(remoteSearch.results, remoteLimit) && (
            <div className="ledger-more">
              <Button variant="secondary" size="sm" data-testid="remote-load-more" disabled={remoteBusy} onClick={() => setRemoteLimit(nextLimit)}>
                {remoteBusy ? <Icon name="spinner" spin /> : <Icon name="plus" />} {t('remote.loadMore')}
              </Button>
            </div>
          )}

          <div className="ledger-foot">
            {!remote && totalPages > 1 && (
              <div className="pagination split-view__pager ledger-pager">
                <button className="pagination-btn" onClick={() => setPage(p => Math.max(1, p - 1))} disabled={page === 1} aria-label={t('rail.previousPage')}>
                  <Icon name="chevron-left" />
                </button>
                <span className="split-view__pager-label">{page} / {totalPages}</span>
                <button className="pagination-btn" onClick={() => setPage(p => Math.min(totalPages, p + 1))} disabled={page === totalPages} aria-label={t('rail.nextPage')}>
                  <Icon name="chevron-right" />
                </button>
              </div>
            )}
            <span className="ledger-foot__end dk-hide-phone">
              <ShortcutsHelp open={shortcutsOpen} onOpenChange={setShortcutsOpen} />
            </span>
          </div>
        </div>

        {selectedModel && (
        <aside className="ledger__pane" data-testid="discover-pane" aria-label={t('ledger.inspector')}>
            <DiscoverDetail
              model={selRemote ? remoteDetail.model : selectedModel}
              estimate={selRemote ? remoteDetail.estimate : estimates[selectedName]}
              contextSize={contextSize}
              onPickContext={setContextSize}
              budget={budget}
              ramAvailable={ramAvailable}
              disk={disk}
              totalGpuMemory={totalGpuMemory}
              fitsGpu={fitsGpu}
              budgetNode={budget.scope === 'cluster' ? budget.nodeName : ''}
              installing={selRemote ? ['starting', 'running'].includes(remoteJob(selectedName)?.state) : isInstalling(selectedName)}
              progress={selRemote ? (remoteJob(selectedName)?.progress ?? 0) : getOperationProgress(selectedName)}
              failed={selRemote ? remoteFailedOp(selectedName) : failedOp(selectedName)}
              onInstall={selRemote ? (name => installRemote(name, { ask: false })) : handleInstall}
              onAskInstall={selRemote ? installRemote : askInstall}
              reclaimOn={installGuard.reclaimOn}
              remoteSize={selRemote ? remoteInstallSize(details.files[selectedName]?.data, chosenFileOf(selectedName)) : null}
              onRetry={selRemote ? (name => { installs.clear(name); installRemote(name) }) : handleRetry}
              installedProfile={installedProfiles[selectedName]}
              onOpen={route => navigate(route)}
              onOpenPage={selRemote ? undefined : openPage}
              onManage={name => setSearchParams(previous => {
                const next = new URLSearchParams(previous)
                next.set('view', 'installed')
                next.set('model', name)
                return next
              })}
              onBack={() => selectModel(null)}
              expandedFiles={expandedFiles}
              setExpandedFiles={setExpandedFiles}
              variantData={selRemote ? remoteDetail.variantData : (selectedModel.has_variants ? variantData[selectedName] : null)}
              variantChoice={selRemote ? remoteDetail.variantChoice : undefined}
              notice={selRemote ? <RemoteNotice row={selectedModel} files={details.files[selectedName]} estimate={details.estimates[selectedName]} onRetry={() => details.requestFiles(selectedName, selectedModel.uri)} t={t} /> : undefined}
              installBlocked={selRemote ? (installBlock(selectedModel, details.files[selectedName]?.data) ? t('remote.gatedHfInstall') : '') : undefined}
              estimateNote={selRemote && remoteDetail.estimate?.source === 'unknown' ? t('remote.noEstimate') : undefined}
              variantDetails={variantDetails}
              onLoadVariantDetail={loadVariantDetail}
              t={t}
            />
        </aside>
        )}
      </div>
      {overlays}
    </div>,
  )
}

// variantSizeLabel renders a variant footprint. memory_bytes is omitempty on
// the wire, so an absent key means the probe could not determine a size; it
// must never render as "0 B", which would read as "needs nothing".
function variantSizeLabel(variant, t) {
  return variant?.memory_bytes ? formatBytes(variant.memory_bytes) : t('variants.unknownSize')
}

// variantFeatureLabel spells out a serving feature.
//
// The vocabulary is short and curated server-side, so each token has a real
// translated name. An unrecognised one still renders as its uppercased token
// rather than being dropped: the server's list can grow ahead of the locale
// files, and a missing string is a worse outcome than an untranslated one when
// the alternative is silently hiding a genuine reason to pick a build.
function variantFeatureLabel(feature, t) {
  return t(`variants.features.${feature}`, { defaultValue: feature.toUpperCase() })
}

function DetailRow({ label, children }) {
  if (!children) return null
  return (
    <tr>
      <th scope="row" className="ledger-detail__label">{label}</th>
      <td className="ledger-detail__value">{children}</td>
    </tr>
  )
}

// VariantDetailPanel is the same detail view a top-level row gets, rendered for
// one variant.
//
// It reuses ModelDetail rather than restating what an entry looks like, so a
// field added to the detail view appears here too. variantData is deliberately
// withheld: a variant's own entry may declare variants of its own, and
// recursing would nest a picker inside a picker two levels deep already. The
// file disclosure gets its own state here because each panel opens and closes
// independently of the parent's.
function VariantDetailPanel({ model, t }) {
  const [expandedFiles, setExpandedFiles] = useState(false)
  return (
    <ModelDetail
      model={model}
      nested
      expandedFiles={expandedFiles}
      setExpandedFiles={setExpandedFiles}
      variantData={null}
      t={t}
    />
  )
}

// variantChoice turns the build list from a menu of installs into a choice: a
// click picks the build and the one Install button installs it. The rows of an
// online repository use it ({ chosen, onChoose }); the gallery passes none.
function ModelDetail({ model, fit, sizeDisplay, vramDisplay, expandedFiles, setExpandedFiles, variantData, variantDetails, onLoadVariantDetail, variantChoice, installing, onInstall, nested, t }) {
  const files = model.additionalFiles || model.files || []
  const name = model.name || model.id
  // Which variant has its details revealed, or null. One at a time: the list is
  // a comparison, and two open panels push the rows being compared apart.
  const [openVariant, setOpenVariant] = useState(null)
  // Escape returns focus to the control that opened the panel, so dismissing by
  // keyboard does not drop the user back at the top of the document.
  const infoRefs = useRef({})
  return (
    <div className={`ledger-detail${nested ? ' ledger-detail--nested' : ''}`}>
      {model.description && (
        // Prose sits outside the label/value table: an eight-line value cell
        // in a grid of one-line ones breaks the rhythm exactly where the eye
        // enters, and the full pane width is roughly double a readable measure.
        <div className="detail-prose">
          <div className="detail-prose__label">{t('detail.description')}</div>
          <div
            className="markdown-body detail-prose__body"
            dangerouslySetInnerHTML={{ __html: renderMarkdown(model.description) }}
          />
        </div>
      )}
      <table className="ledger-detail__table">
        <tbody>
          <DetailRow label={t('detail.gallery')}>
            {model.gallery && (
              <Tag>
                {typeof model.gallery === 'string' ? model.gallery : model.gallery.name || '—'}
              </Tag>
            )}
          </DetailRow>
          <DetailRow label={t('detail.backend')}>
            {model.backend && (
              <Tag>
                {model.backend}
              </Tag>
            )}
          </DetailRow>
          <DetailRow label={t('detail.size')}>
            {sizeDisplay && sizeDisplay !== '0 B' ? sizeDisplay : null}
          </DetailRow>
          <DetailRow label={t('detail.vram')}>
            {vramDisplay && vramDisplay !== '0 B' ? (
              <span className="ledger-detail__vram">
                {vramDisplay}
                {fit !== null && (
                  <span className={`ledger-detail__fit ledger-detail__fit--${fit ? 'ok' : 'bad'}`}>
                    <Icon name="cpu" /> {fit ? t('detail.fitsGpu') : t('detail.mayNotFitGpu')}
                  </span>
                )}
              </span>
            ) : null}
          </DetailRow>
          {variantData?.loading && (
            <DetailRow label={t('variants.title')}>
              <span className="ledger-detail__muted">
                <Icon name="spinner" spin className="icon-before" />{t('variants.loading')}
              </span>
            </DetailRow>
          )}
          {variantData?.variants?.length > 0 && (
            <DetailRow label={t('variants.title')}>
              <div className={`variant-list${variantChoice ? ' variant-list--choice' : ''}`}>
                {variantData.variants.map(v => {
                  const isAuto = v.model === variantData.auto_selected
                  const detail = variantDetails?.[v.model]
                  const detailOpen = openVariant === v.model
                  const panelId = `variant-detail-${v.model}`
                  return (
                    <div
                      key={v.model}
                      className="variant-entry"
                      onKeyDown={(e) => {
                        if (e.key !== 'Escape' || !detailOpen) return
                        // Stops the row's own expansion, and any dialog above
                        // it, from also closing on the same keystroke.
                        e.stopPropagation()
                        setOpenVariant(null)
                        infoRefs.current[v.model]?.focus()
                      }}
                    >
                    {/* A separate control, not a region of the install button:
                        nesting it would be invalid markup and, worse, would
                        make "tell me more" a click on "install this". It leads
                        the row because it acts on the name that follows it. */}
                    {!variantChoice && <button
                      type="button"
                      ref={(el) => { infoRefs.current[v.model] = el }}
                      className="variant-row__info"
                      aria-expanded={detailOpen}
                      aria-controls={detailOpen ? panelId : undefined}
                      // Named after the build it describes: a column of
                      // identical "Details" buttons tells a screen reader
                      // user nothing about which row they are on.
                      aria-label={detailOpen
                        ? t('variants.hideDetails', { variant: v.model })
                        : t('variants.showDetails', { variant: v.model })}
                      onClick={(e) => {
                        e.stopPropagation()
                        if (detailOpen) { setOpenVariant(null); return }
                        setOpenVariant(v.model)
                        onLoadVariantDetail?.(v.model)
                      }}
                    >
                      <Icon name="info" />
                    </button>}
                    {/* Listing the alternatives without offering them made the
                        detail view read as a menu that could not be ordered
                        from; installing one is the same call the split-button
                        chevron already makes. */}
                    <button
                      type="button"
                      className={`variant-row${v.fits ? '' : ' variant-row--unfit'}`}
                      disabled={installing}
                      aria-label={variantChoice ? t('remote.chooseBuild', { variant: v.model }) : t('variants.installVariant', { variant: v.model })}
                      aria-pressed={variantChoice ? variantChoice.chosen === v.model : undefined}
                      data-testid={variantChoice ? 'remote-variant' : undefined}
                      onClick={(e) => { e.stopPropagation(); if (variantChoice) variantChoice.onChoose(v.model); else onInstall(name, v.model) }}
                    >
                      <span className="variant-row__name">{v.label || v.model}</span>
                      {/* A choice among builds of one repository shares one backend, which the pane already names above. */}
                      <span className="variant-row__backend">{variantChoice ? '' : (v.backend || t('variants.unknownBackend'))}</span>
                      {/* Its own column rather than appended to the backend
                          cell, so precision lines up down the list and two
                          builds can be compared by scanning rather than by
                          reading. An entry naming no weight format says so:
                          an empty cell in an aligned column reads as a
                          rendering fault. */}
                      <span
                        className={`variant-row__quant${v.quantization ? '' : ' variant-row__quant--unknown'}`}
                        title={t('variants.quantizationTitle')}
                      >
                        {v.quantization || t('variants.unknownQuantization')}
                      </span>
                      <span className="variant-row__size">{variantSizeLabel(v, t)}</span>
                      <span className="variant-row__status">
                        {isAuto && <StatusChip tone="ok" icon="check-circle" label={t('variants.autoSelected')} />}
                        {v.fitNote && <StatusChip tone={FIT_CHIP_TONE[v.fitTone] || 'idle'} label={v.fitNote} />}
                        {v.recommended && !isAuto && <Tag tone="accent">{t('remote.recommended')}</Tag>}
                        {!v.fits && !v.fitNote && <StatusChip tone="warn" label={t('variants.doesNotFit')} />}
                        {v.is_base && !isAuto && <Tag>{t('variants.base')}</Tag>}
                        {/* The room the detail row has over the dropdown is
                            spent here: "DFLASH" names nothing to a user who
                            has not met it, whereas the spelled-out feature
                            says why this build is worth choosing. */}
                        {(v.features || []).map(f => (
                          <Tag key={f} tone="accent" icon="bolt">{variantFeatureLabel(f, t)}</Tag>
                        ))}
                      </span>
                      <Icon name={variantChoice ? (variantChoice.chosen === v.model ? 'check-circle' : 'circle') : 'download'} className="variant-row__action" />
                    </button>
                    {detailOpen && (
                      // An inline disclosure rather than a modal. This is
                      // already inside an expanded row, and a dialog opened
                      // from there stacks a dismissal on top of a dismissal
                      // for what is a few more lines of the same entry. The
                      // rule and inset carry the third level instead.
                      <div className="variant-detail" id={panelId}>
                        {(!detail || detail.loading) && (
                          <div className="variant-detail__state">
                            <Icon name="spinner" spin />
                            <span>{t('variants.detailsLoading')}</span>
                          </div>
                        )}
                        {detail?.error && (
                          // Stated, not blank: an empty panel reads as a
                          // rendering fault rather than as a lookup that
                          // failed.
                          <div className="variant-detail__state variant-detail__state--error" role="status">
                            <Icon name="warning" />
                            <span>{t('variants.detailsUnavailable', { variant: v.model })}</span>
                          </div>
                        )}
                        {detail?.entry && <VariantDetailPanel model={detail.entry} t={t} />}
                      </div>
                    )}
                    </div>
                  )
                })}
              </div>
            </DetailRow>
          )}
          <DetailRow label={t('detail.license')}>
            {model.license && <span>{model.license}</span>}
          </DetailRow>
          <DetailRow label={t('detail.tags')}>
            {model.tags?.length > 0 && (
              <div className="ledger-detail__tags">
                {model.tags.map(tag => (
                  <Tag key={tag}>{tag}</Tag>
                ))}
              </div>
            )}
          </DetailRow>
          <DetailRow label={t('detail.links')}>
            {model.urls?.length > 0 && (
              <div className="ledger-detail__links">
                {model.urls.map((url, i) => (
                  <a key={i} className="dk-link" href={safeHref(url)} target="_blank" rel="noopener noreferrer">
                    <Icon name="external-link" className="icon-before" />{url}
                  </a>
                ))}
              </div>
            )}
          </DetailRow>
          {model.trustRemoteCode && (
            <DetailRow label={t('detail.warning')}>
              <Tag tone="error" icon="alert-circle">
                {t('detail.requiresTrustRemoteCode')}
              </Tag>
            </DetailRow>
          )}
          {files.length > 0 && (
            <DetailRow label={t('detail.files')}>
              <div>
                <Button variant="secondary" size="sm" aria-expanded={expandedFiles} onClick={(e) => { e.stopPropagation(); setExpandedFiles(!expandedFiles) }}>
                  <Icon name={`chevron-${expandedFiles ? 'down' : 'right'}`} />
                  {t('detail.fileCount', { count: files.length })}
                </Button>
                {expandedFiles && (
                  <div className="dk-table-wrap ledger-files">
                    <table className="dk-table dk-table--compact">
                      <thead>
                        <tr>
                          <th scope="col">{t('detail.filename')}</th>
                          <th scope="col">{t('detail.uri')}</th>
                          <th scope="col">{t('detail.sha256')}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {files.map((f, i) => (
                          <tr key={i}>
                            <td className="dk-table-id">{f.filename || '—'}</td>
                            <td className="ledger-files__uri">{f.uri || '—'}</td>
                            <td className="dk-table-id">
                              {f.sha256 ? f.sha256.substring(0, 16) + '...' : '—'}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            </DetailRow>
          )}
        </tbody>
      </table>
    </div>
  )
}

// VramByContext plots the estimate the fits filter actually tests against, at
// every context length the page asks the server for.
//
// It exists because a single number answers the wrong question. "Needs 6.2 GB"
// invites "so will it run?", and the honest answer is usually "yes, up to a
// 32k context" - which is a shape, not a number. The limit line is what makes
// the bars mean anything, so a host with no GPU gets no chart at all rather
// than a chart with nothing to compare against.
function VramByContext({ estimate, contextSize, onPickContext, totalGpuMemory, hasGpu = true, t }) {
  if (!(totalGpuMemory > 0)) return null
  const points = CONTEXT_SIZES
    .map((ctx, i) => ({ ctx, label: CONTEXT_LABELS[i], bytes: estimate?.estimates?.[String(ctx)]?.vramBytes || 0 }))
    .filter(p => p.bytes > 0)
  // One bar compares with nothing; the stat grid already states that number.
  if (points.length < 2) return null

  const limit = totalGpuMemory * 0.95
  const max = Math.max(limit, ...points.map(p => p.bytes)) * 1.12
  const over = points.filter(p => p.bytes > limit).length
  const lastFitting = points.reduce((acc, p) => (p.bytes <= limit ? p : acc), null)

  let verdictClass = 'ok'
  let verdict = t('chart.fitsEverywhere')
  if (over === points.length) {
    verdictClass = 'bad'
    verdict = t('chart.fitsNowhere')
  } else if (over > 0) {
    // Warn, however many sizes are over. A model that fits at 8k but not 32k is
    // a trade-off, not a fault, and it stays installable — reserving the error
    // tone for "fits nowhere" keeps that distinction legible.
    verdictClass = 'warn'
    verdict = t('chart.fitsUpTo', { context: lastFitting.label })
  }

  // Heights are resolved in pixels against a known plot height rather than as
  // percentages. A percentage would resolve against the column box, which also
  // holds the value label, so the tallest bars would overflow it.
  const track = CHART_HEIGHT - CHART_LABEL_ROOM

  return (
    <div className="discover__chart">
      <span className="discover__chart-title">{t(hasGpu ? 'chart.title' : 'chart.titleRam')}</span>
      <div className="discover__chart-plot">
        <div
          className="discover__chart-limit"
          style={{ '--discover-limit': `${(limit / max) * track}px` }}
        />
        {points.map(p => {
          const unfit = p.bytes > limit
          return (
            <button
              type="button"
              key={p.ctx}
              className={`discover__chart-col${p.ctx === contextSize ? ' discover__chart-col--on' : ''}`}
              aria-pressed={p.ctx === contextSize}
              // The bars read the context size out and set it: the slider in
              // the filter band writes the same value, and picking the length
              // you care about here is the same gesture as reading its bar.
              onClick={() => onPickContext(p.ctx)}
              title={t('chart.barTitle', { context: p.label, vram: formatBytes(p.bytes) })}
            >
              <span className="discover__chart-value">{formatBytes(p.bytes)}</span>
              <span
                className={`discover__chart-bar${unfit ? ' discover__chart-bar--over' : ''}`}
                style={{ '--discover-bar': `${(p.bytes / max) * track}px` }}
              />
            </button>
          )
        })}
      </div>
      {/* The axis is its own row so every column shares one baseline, which a
          label inside each column cannot guarantee once the values above them
          wrap differently. */}
      <div className="discover__chart-axis" aria-hidden="true">
        {points.map(p => (
          <span key={p.ctx} className={p.ctx === contextSize ? 'discover__chart-axis-on' : undefined}>{p.label}</span>
        ))}
      </div>
      {/* The dashed line's name sits under the plot, not on it, where it would
          cover the bars it is meant to be read against. */}
      <span className="discover__chart-limit-label">{t('chart.available', { vram: formatBytes(totalGpuMemory) })}</span>
      <p className={`discover__chart-verdict discover__chart-verdict--${verdictClass}`}>
        <Icon name="cpu" /> {verdict}
      </p>
    </div>
  )
}

// FitSummary says in a sentence what the memory bars below it show. The words
// carry the verdict; the bars and their colour repeat it.
function FitSummary({ fit, hasGpu, ramAvailable, contextLabel, budgetNode, t }) {
  if (!fit) return null
  const gb = bytes => gbLabel(bytes)
  const sentence = fit.state === 'fits'
    ? t('ledger.summary.fits', { need: gb(fit.need), free: gb(fit.amount), context: contextLabel })
    : fit.state === 'spill'
      ? t('ledger.summary.spill', { need: gb(fit.need), cpu: gb(fit.amount), context: contextLabel })
      : hasGpu
        ? t('ledger.summary.overGpu', { need: gb(fit.need), over: gb(fit.amount), context: contextLabel })
        : t('ledger.summary.overRam', { need: gb(fit.need), over: gb(fit.amount), context: contextLabel })
  const gpuUsed = Math.min(fit.need, fit.limit)
  const cpuPart = fit.state === 'fits' ? 0 : Math.min(fit.need - fit.limit, ramAvailable || 0)
  const where = budgetNode ? t('ledger.summary.onNode', { node: budgetNode }) : ''
  return (
    <section className="ledger-fitblock" data-fit={fit.state} data-testid="fit-summary" aria-labelledby="fit-summary-h">
      <h3 className="detail-pane__label" id="fit-summary-h">{t('ledger.summary.title')}{where}</h3>
      <p className="ledger-fitblock__words">
        <Icon name={fit.state === 'fits' ? 'check-circle' : fit.state === 'spill' ? 'alert-circle' : 'close-circle'} />
        <span>{sentence}</span>
      </p>
      <div className="ledger-fitblock__rows">
        <div className="ledger-fitblock__row">
          <span className="ledger-fitblock__dev">{hasGpu ? t('ledger.summary.gpu') : t('ledger.summary.ram')}</span>
          <span className="ledger-fit__bar" aria-hidden="true"><span className="ledger-fit__fill" style={fitStyle(gpuUsed / fit.total)} /></span>
          <span className="ledger-fitblock__fig">{gbNumber(gpuUsed)} / {gbNumber(fit.total)} GB</span>
        </div>
        {hasGpu && ramAvailable > 0 && fit.state !== 'fits' && (
          <div className="ledger-fitblock__row">
            <span className="ledger-fitblock__dev">{t('ledger.summary.ram')}</span>
            <span className="ledger-fit__bar" aria-hidden="true"><span className="ledger-fit__fill" style={fitStyle(cpuPart / ramAvailable)} /></span>
            <span className="ledger-fitblock__fig">{gbNumber(cpuPart)} / {gbNumber(ramAvailable)} GB</span>
          </div>
        )}
      </div>
    </section>
  )
}

// DiscoverDetail is the inspector with a model selected. It owns the part a
// table row could not hold - the headline numbers, the fit summary, the VRAM
// curve and the actions - and hands the rest to ModelDetail, which already
// knows how to render an entry's fields and is shared with the per-variant
// panel.
function DiscoverDetail({
  model, estimate, contextSize, onPickContext, budget, ramAvailable, disk, totalGpuMemory, fitsGpu, budgetNode,
  installing, progress, failed, onInstall, onRetry, installedProfile, onOpen, onOpenPage, onManage, onBack,
  expandedFiles, setExpandedFiles, variantData, variantDetails, onLoadVariantDetail,
  variantChoice, notice, installBlocked, estimateNote, onAskInstall, reclaimOn, remoteSize, t,
}) {
  const name = model.name || model.id
  const sizeDisplay = estimate?.sizeDisplay
  const vramBytes = estimate?.estimates?.[String(contextSize)]?.vramBytes
  const fit = fitsGpu(vramBytes)
  const ledgerFit = fitFor(vramBytes, budget, ramAvailable)
  const contextLabel = CONTEXT_LABELS[CONTEXT_SIZES.indexOf(contextSize)]
  const headroom = totalGpuMemory > 0 && vramBytes ? totalGpuMemory * 0.95 - vramBytes : null
  const openUseCases = modelUseCases(installedProfile)
  const leaves = leavesFree(disk, estimate?.sizeBytes)
  const canInstall = !installing && !model.installed
  const gallerySize = useGalleryInstallSize({
    name, hasVariants: model.has_variants, estimate, enabled: reclaimOn && remoteSize === null && canInstall,
  })
  const plan = useInstallPlan(reclaimOn && canInstall ? (remoteSize ?? gallerySize) : 0)
  const failedLimit = failed ? failed.limit || storageLimitOf(failed) : null

  return (
    <ModelLifecycleDetailShell
      testId="discover"
      icon={groupForEntity(model).icon}
      name={model.title || name}
      lede={model.description ? stripMarkdown(model.description).slice(0, 220) : null}
      ledeTitle={model.description ? stripMarkdown(model.description) : null}
      onBack={onBack}
      backLabel={t('ledger.closeInspector')}
      closeIcon
      warning={model.trustRemoteCode ? t('detail.requiresTrustRemoteCode') : null}
      error={failed && !failedLimit ? t('ledger.failedInstall', { message: failed.error }) : null}
      actions={(
        <>
          {installing ? (
            <div className="inline-install">
              <div className="inline-install__row">
                <div className="operation-spinner" />
                <span className="inline-install__label">
                  {progress > 0 ? t('table.installingPct', { percent: Math.round(progress) }) : `${t('table.installing')}...`}
                </span>
              </div>
              {progress > 0 && (
                <div className="ledger-progress ledger-progress--wide" aria-hidden="true">
                  <span className="ledger-progress__bar" style={fitStyle(progress / 100)} />
                </div>
              )}
            </div>
          ) : model.installed ? (
            <>
              {openUseCases.map(useCase => <ModelLaunch key={useCase.cap} useCase={useCase} model={name} label={t('lifecycle.actions.open', { useCase: t(`lifecycle.open.${useCase.labelKey}`) })} className="dk-btn dk-btn--primary dk-btn--sm" />)}
              <Button variant="ghost" size="sm" icon="sliders" onClick={() => onManage(name)}>
                {t('lifecycle.actions.manageInstallation')}
              </Button>
            </>
          ) : failed ? (
            <Button variant="primary" size="sm" icon="refresh" onClick={() => onRetry(name, failed)} data-testid="discover-install">
              {t('ledger.retry')}
            </Button>
          ) : (
            // With the heads-up on screen the person has read it; without one
            // the click checks again before it starts.
            <Button variant="primary" size="sm" icon="download" onClick={() => (plan ? onInstall : onAskInstall)(name)} disabled={!!installBlocked} title={installBlocked || undefined} data-testid="discover-install">
              {t('actions.install')}
            </Button>
          )}
          {onOpenPage && (
            <Button variant="ghost" size="sm" icon="arrow-right" onClick={() => onOpenPage(name)} data-testid="inspector-open-page" aria-keyshortcuts="o">
              {t('page.openDetails')}
            </Button>
          )}
        </>
      )}
      stats={[
        { label: t('detail.size'), value: sizeDisplay && sizeDisplay !== '0 B' ? sizeDisplay : '—' },
        { label: t(budget.hasGpu ? 'detail.vramAt' : 'detail.memoryAt', { context: contextLabel }), value: vramBytes ? formatBytes(vramBytes) : '—' },
        {
          // Headroom is headroom somewhere. On a distributed controller that
          // somewhere is a worker, and an unqualified figure reads as this
          // machine's, which is the confusion the cluster reading exists to
          // end.
          label: budgetNode ? t('detail.headroomOn', { node: budgetNode }) : t('detail.headroom'),
          value: headroom === null ? '—' : (headroom < 0 ? '−' : '') + formatBytes(Math.abs(headroom)),
          tone: headroom === null ? undefined : headroom < 0 ? 'bad' : 'ok',
        },
      ]}
    >
      {notice}
      {failedLimit && <StorageLimitFailure limit={failedLimit} />}
      {!failedLimit && <InstallHeadsUp plan={plan} />}

      {canInstall && leaves !== null && (
        <p className={`ledger-leaves${leaves < 0 ? ' ledger-leaves--short' : ''}`} data-testid="leaves-free">
          {leaves < 0
            ? t('disk.notEnough', { amount: gbLabel(-leaves), size: gbLabel(estimate.sizeBytes) })
            : t('disk.leaves', { size: gbLabel(estimate.sizeBytes), amount: gbLabel(leaves) })}
        </p>
      )}

      {estimateNote && <p className="ledger-estimate-note" data-testid="estimate-note">{estimateNote}</p>}

      <FitSummary
        fit={ledgerFit}
        hasGpu={budget.hasGpu}
        ramAvailable={ramAvailable}
        contextLabel={contextLabel}
        budgetNode={budgetNode}
        t={t}
      />

      <VramByContext
        estimate={estimate}
        contextSize={contextSize}
        onPickContext={onPickContext}
        totalGpuMemory={totalGpuMemory}
        hasGpu={budget.hasGpu}
        t={t}
      />

      {/* sizeDisplay and vramDisplay are withheld: the stat grid above already
          states both, and ModelDetail drops a row whose value is empty. */}
      <ModelDetail
        model={model}
        fit={fit}
        expandedFiles={expandedFiles}
        setExpandedFiles={setExpandedFiles}
        variantData={variantData}
        variantDetails={variantDetails}
        onLoadVariantDetail={onLoadVariantDetail}
        variantChoice={variantChoice}
        installing={installing}
        onInstall={onAskInstall}
        nested
        t={t}
      />
    </ModelLifecycleDetailShell>
  )
}
