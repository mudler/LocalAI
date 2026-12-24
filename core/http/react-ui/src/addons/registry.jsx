/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../context/AuthContext'
import { FEATURE_ADDONS } from '../utils/capabilities'
import { apiUrl, basePath } from '../utils/basePath'
import { addonsApi } from '../utils/addonsClient'
import { pollDelay } from '../components/catalog/catalogState'
import { resolveManage, resolveTab } from '../components/addons/addonState'
import Dialog from '../components/Dialog'
import SideSheet from '../components/SideSheet'
import { createHostSDK, ICON_NAMES } from './sdk'
import { loadAddonUI } from './loader'
import { createRuntimeManager } from './runtime'
import { availableChatActions, navigationItems as buildNavigation, shouldPoll } from './registryState'
import { host } from './hostServices'
import { RegistryContext } from './registryContext'
import AddonErrorBoundary from './AddonErrorBoundary'
import ApprovalFrame from './ApprovalFrame'
import { actionArguments, proposalIdOf, rendererFor, resultText } from './slots'
import { createRegistryRequests } from './registryRequests'
import { dispatchHomeCommand } from './homeCommands'
import { dispatchModelAction } from './modelActions'
import { asksForSomething } from './delegationCalls'
import SetupPanel from '../components/addons/panel/LazySetupPanel'
import PlacePicker from '../components/places/LazyPlacePicker'
import { localizedText } from '../components/addons/addonState'
import './shell.css'

// The add-on registry of the shell. It polls the apps list while something
// needs it (the navigation of the Add-ons tab, an add-on page, a chat
// action), keeps one runtime instance per loaded add-on UI and applies every
// list to them: an add-on the owner disabled, removed, restarted or updated
// is withdrawn on the next list, never on the add-on's own say-so.
//
// What an add-on contributes (pages, navigation, chat actions) is stored per
// add-on and generation and read from here by the host; nothing is registered
// anywhere else, so withdrawing an instance removes every slot at once.

const EMPTY = { status: 'idle', apps: [], error: null }

function guarded(build) {
  try { return build() } catch { return [] }
}

export function AddonRegistryProvider({ children, api = addonsApi }) {
  const { hasFeature, user, isAdmin, sessionEpoch, captureSessionAuthority } = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  const { t, i18n } = useTranslation('addons')
  // With add-ons off the server answers 503 on every add-on route, so the
  // registry waits for /api/features and calls none of them then. An unreadable
  // answer counts as on.
  const [serverOn, setServerOn] = useState(null)
  useEffect(() => {
    const ctl = new AbortController()
    fetch(apiUrl('/api/features'), { signal: ctl.signal })
      .then(r => r.json())
      .then(f => setServerOn(f?.addons !== false))
      .catch(() => { if (!ctl.signal.aborted) setServerOn(true) })
    return () => ctl.abort()
  }, [])
  const allowed = hasFeature(FEATURE_ADDONS) && serverOn === true
  const [list, setList] = useState(EMPTY)
  const requests = useMemo(() => createRegistryRequests(), [])
  // The opaque auth epoch also changes on same-user refresh. Invalidate reads
  // and pending Home dispatch synchronously, before effect cleanup can run.
  const actor = `${user?.id || ''}:${allowed}:${isAdmin}:${sessionEpoch}`
  const authority = useRef({ actor, allowed, list: EMPTY })
  // Render only reads the ref: a render that React discards (concurrent or
  // StrictMode) must not change the scope of live requests. A render for a new
  // actor shows an empty list at once, and the layout effect below commits
  // the new scope before the browser paints and before any passive effect.
  const viewed = authority.current.actor === actor ? authority.current.list : EMPTY
  useLayoutEffect(() => {
    requests.setScope(actor)
    if (authority.current.actor !== actor) authority.current = { actor, allowed, list: EMPTY }
    authority.current.allowed = allowed
  }, [requests, actor, allowed])
  const [consumers, setConsumers] = useState(0)
  const [layers, setLayers] = useState([])
  const navigateRef = useRef(navigate)
  navigateRef.current = navigate
  const viewerRef = useRef({ isAdmin, hasFeature })
  viewerRef.current = { isAdmin, hasFeature }
  const notifierRef = useRef(null)
  const locationsRef = useRef(new Map())
  const listeners = useRef(new Set())
  const tick = useRef(null)
  const layerSeq = useRef(0)
  const presentRef = useRef(null)
  const stateRef = useRef({ apps: [], instances: [] })

  // The setup panel of one add-on, over whatever page shows. One at a time:
  // an add-on that asks again while it is open changes nothing in it.
  const [setupPanel, setSetupPanel] = useState(null)
  // Counts the changes the panel made, so that a host page showing the same
  // setup reads it again.
  const [setupRevision, setSetupRevision] = useState(0)
  const pathRef = useRef(location.pathname)
  pathRef.current = location.pathname
  const openSetup = useCallback((app, role = '') => {
    if (!app || !asksForSomething(app.delegable, app.reminders)) return false
    setSetupPanel(prev => prev || { app, role, path: pathRef.current })
    return true
  }, [])
  const openSetupRef = useRef(openSetup)
  openSetupRef.current = openSetup

  // The place picker that an add-on opened. The promise of the add-on settles
  // with what the person confirmed, or null.
  const [placePick, setPlacePick] = useState(null)
  const placePickRef = useRef(null)
  const endPlacePick = useCallback((result) => {
    const open = placePickRef.current
    if (!open) return
    placePickRef.current = null
    setPlacePick(null)
    // A confirm that failed or was left partway still saved some places: the
    // add-on hears of those.
    open.resolve(result || (open.saved.length ? [...open.saved] : null))
  }, [])
  const pickPlaceRef = useRef(null)
  pickPlaceRef.current = (app, spec, signal) => new Promise((resolve, reject) => {
    if (!app?.delegable?.includes('connector.notify')) { reject(new Error('This add-on does not send messages')); return }
    if (placePickRef.current || signal.aborted) { resolve(null); return }
    const open = { app, spec, path: pathRef.current, resolve, saved: [] }
    placePickRef.current = open
    signal.addEventListener('abort', () => { if (placePickRef.current === open) endPlacePick(null) }, { once: true })
    setPlacePick(open)
  })

  // One stack of host-owned layers. Every layer is tied to an add-on and a
  // generation and closes with it (see the effect below).
  const pushLayer = useCallback((addonId, generation, kind, spec) => {
    const id = ++layerSeq.current
    setLayers(prev => [...prev, { id, addonId, generation, kind, spec }])
    return { close: () => setLayers(prev => prev.filter(l => l.id !== id)) }
  }, [])

  const manager = useMemo(() => {
    const load = (app, { signal, setDirty }) => loadAddonUI({
      app,
      signal,
      document,
      origin: window.location.origin,
      basePath,
      iconNames: ICON_NAMES,
      createSDK: ({ signal: own }) => createHostSDK({
        addonId: app.id,
        generation: app.generation,
        signal: own,
        pages: app.ui.pages || [],
        host: { ...host, viewer: { isAdmin: () => viewerRef.current.isAdmin === true, hasFeature: (name) => viewerRef.current.hasFeature(name) === true } },
        bindings: {
          navigate: (path, options) => navigateRef.current(path, options),
          notify: (kind, message) => notifierRef.current?.(kind, message),
          setDirty,
          current: () => locationsRef.current.get(app.id),
          openLayer: (kind, spec) => pushLayer(app.id, app.generation, kind, spec),
          presentApproval: (proposalId) => presentRef.current?.(app.id, app.generation, proposalId),
          // The add-on names only a role. The panel takes everything else from
          // the server, and the person.
          openSetup: (spec) => openSetupRef.current(stateRef.current.apps.find(a => a.id === app.id), spec.role),
          // One picker at a time: a second ask while it is open is answered
          // as a cancel. A withdrawn add-on closes its picker.
          pickPlace: (spec) => pickPlaceRef.current(stateRef.current.apps.find(a => a.id === app.id), spec, own),
        },
      }),
    })
    return createRuntimeManager({ load, onChange: () => listeners.current.forEach(fn => fn()) })
  }, [pushLayer])

  const subscribe = useCallback((fn) => { listeners.current.add(fn); return () => listeners.current.delete(fn) }, [])
  const instances = useSyncExternalStore(subscribe, manager.snapshot, manager.snapshot)

  // The Apps tab reads the same list on its own cadence and feeds it here, so
  // that page is never read twice. Everywhere else the registry reads it.
  const params = new URLSearchParams(location.search)
  const appsTabOwnsList = location.pathname.replace(/\/+$/, '') === '/app/addons'
    && !resolveManage(params, isAdmin) && resolveTab(params.get('tab'), isAdmin) === 'apps'
  const publish = useCallback((next) => {
    authority.current.list = next
    setList(next)
    manager.revalidate(next.apps)
    if (next.status === 'error') { manager.disposeAll(); setLayers([]) }
  }, [manager])
  const ingest = useCallback((apps) => {
    if (authority.current.actor === actor && authority.current.allowed) publish({ status: 'ready', apps, error: null })
  }, [publish, actor])

  const refresh = useCallback(async (signal) => {
    if (!authority.current.allowed) return null
    return requests.read(s => api.apps.list(s), publish, signal)
  }, [api, publish, requests])

  // Navigation always reads the authenticated installed view again. Even a
  // response racing logout or a newer request cannot authorize this click.
  const navigateHomeCommand = useCallback((command, options) => dispatchHomeCommand(command, {
    refresh, current: () => authority.current, navigate: path => navigateRef.current(path),
  }, options), [refresh])

  const navigateModelAction = useCallback(command => dispatchModelAction(command, {
    sessionCurrent: captureSessionAuthority(), refresh, current: () => authority.current, navigate: path => navigateRef.current(path),
  }), [refresh, captureSessionAuthority])

  // Mounted consumers keep a bounded chain alive even after disable/failure.
  // The same reference count and cadence serve Home, slots and navigation.
  const pathname = location.pathname.replace(/\/+$/, '')
  const onAddonsPage = pathname === '/app/addons' || pathname.startsWith('/app/addons/')
  const polling = shouldPoll({ allowed, onAddonsPage, apps: list.apps, status: list.status, consumers })
  useEffect(() => {
    if (!polling || appsTabOwnsList) return undefined
    const ctl = new AbortController()
    let alive = true
    let failures = 0
    let timer = null
    const run = async () => {
      const apps = await refresh(ctl.signal)
      if (!alive) return
      failures = apps === null ? failures + 1 : 0
      timer = setTimeout(run, pollDelay(failures, document.hidden))
    }
    tick.current = () => { clearTimeout(timer); if (alive) run() }
    run()
    return () => { alive = false; ctl.abort(); clearTimeout(timer); tick.current = null }
  }, [polling, refresh, appsTabOwnsList, actor])

  // A changed actor or auth session never keeps old add-on code or caches.
  useEffect(() => {
    manager.disposeAll()
    setLayers([])
    setSetupPanel(null)
    endPlacePick(null)
    authority.current.list = EMPTY
    setList(EMPTY)
  }, [manager, actor, endPlacePick])

  // Layers of a withdrawn add-on close with it.
  useEffect(() => {
    setLayers(prev => {
      const live = prev.filter(l => {
        const inst = instances.find(i => i.id === l.addonId)
        return inst && inst.status === 'ready' && inst.generation === l.generation
      })
      return live.length === prev.length ? prev : live
    })
  }, [instances])

  // The panel closes when the person leaves the page it was opened over, and
  // when its add-on is removed or replaced by another version.
  useEffect(() => { setSetupPanel(prev => (prev && prev.path !== location.pathname ? null : prev)) }, [location.pathname])
  useEffect(() => { if (placePickRef.current && placePickRef.current.path !== location.pathname) endPlacePick(null) }, [location.pathname, endPlacePick])
  useEffect(() => {
    if (list.status !== 'ready') return
    setSetupPanel(prev => {
      if (!prev) return prev
      const now = list.apps.find(a => a.id === prev.app.id)
      return now && now.version === prev.app.version ? prev : null
    })
  }, [list])

  useEffect(() => () => { requests.setScope(Symbol('unmounted')); manager.disposeAll() }, [manager, requests])

  stateRef.current = { apps: list.apps, instances }

  const acquire = useCallback(() => {
    let done = false
    setConsumers(n => n + 1)
    return () => { if (!done) { done = true; setConsumers(n => Math.max(0, n - 1)) } }
  }, [])

  // The host's approval frame for a stored proposal of an add-on. Confirm and
  // Cancel are the frame's own; the add-on's card only draws the details.
  // The open dialog keeps the add-on loaded and its list read: the button that
  // opened it goes away once the change is decided, and without a hold of its
  // own the dialog would close before it says the outcome.
  const presentApproval = useCallback((addonId, generation, proposalId) => {
    const keep = () => {
      const app = stateRef.current.apps.find(a => a.id === addonId)
      const held = app ? manager.hold(app) : null
      const done = acquire()
      return () => { held?.release(); done() }
    }
    return pushLayer(addonId, generation, 'dialog', {
      title: t('approval.title'),
      render: ({ close }) => (
        <Keep keep={keep}>
          <ApprovalFrame addonId={addonId} proposalId={proposalId} onClose={close} />
        </Keep>
      ),
    })
  }, [pushLayer, manager, acquire, t])
  presentRef.current = presentApproval

  // Runs one declared chat action. A component target opens the add-on's
  // component in a host dialog. A tool target is one typed call of the add-on
  // for the tool the manifest named, through the SDK of that add-on, and the
  // answer is drawn by its declared tool-result renderer or the generic view.
  const runAction = useCallback(async (c, context) => {
    const { apps, instances: live } = stateRef.current
    const app = apps.find(a => a.id === c.addonId)
    const instance = live.find(i => i.id === c.addonId)
    if (!app || !instance || instance.status !== 'ready' || instance.generation !== c.generation) return false
    if (c.target.component) {
      const Body = c.Component
      pushLayer(c.addonId, c.generation, 'dialog', {
        title: c.label,
        render: ({ close }) => <Body {...(context || {})} close={close} />,
      })
      return true
    }
    const args = actionArguments(c, context)
    if (!args || !c.sdk) return false
    let payload
    try {
      payload = await c.sdk.api.read({ arguments: args })
    } catch {
      // The page has no notifier of its own, so the host says it in a dialog.
      pushLayer(c.addonId, c.generation, 'dialog', {
        title: c.label,
        render: () => <p role="alert" data-testid="addon-action-failed">{t('slots.actionFailed', { label: c.label })}</p>,
      })
      return false
    }
    const proposalId = proposalIdOf(payload)
    if (proposalId) {
      presentApproval(c.addonId, c.generation, proposalId)
      return true
    }
    const latest = stateRef.current
    const Renderer = rendererFor(latest.apps.find(a => a.id === c.addonId), latest.instances.find(i => i.id === c.addonId), 'tool-result', args.tool)
    pushLayer(c.addonId, c.generation, 'dialog', {
      title: c.label,
      render: () => (Renderer
        ? <Renderer result={payload} tool={args.tool} />
        : <pre className="ao-result" data-testid="addon-result">{resultText(payload)}</pre>),
    })
    return true
  }, [pushLayer, presentApproval, t])

  const value = useMemo(() => ({
    // Whether the server said if add-ons are on: until then `allowed` is false
    // only because the answer is not in yet.
    actor,
    known: serverOn !== null,
    status: viewed.status,
    apps: viewed.apps,
    error: viewed.error,
    instances,
    allowed,
    refresh,
    navigateHomeCommand,
    navigateModelAction,
    ingest,
    acquire,
    language: i18n.language,
    runAction,
    openLayer: pushLayer,
    presentApproval,
    openSetup,
    setupRevision,
    hold: (app) => manager.hold(app),
    reload: (app) => manager.reload(app),
    // Loads a withdrawn instance again, once, however many places ask.
    revive: (app) => { if (manager.get(app.id)?.status === 'unavailable') manager.reload(app) },
    setNotifier: (fn) => { notifierRef.current = fn },
    setLocation: (id, loc) => { locationsRef.current.set(id, loc) },
    // Both lists are built from add-on supplied data. A failure while building
    // them leaves the host with no entries, never with a broken render.
    navigationItems: guarded(() => buildNavigation(list.apps, { language: i18n.language })),
    chatActions: guarded(() => availableChatActions(instances, list.apps, { hasFeature: () => allowed })),
  }), [actor, serverOn, list, viewed, instances, allowed, refresh, navigateHomeCommand, navigateModelAction, ingest, acquire, manager, i18n.language, runAction, pushLayer, presentApproval, openSetup, setupRevision])

  const boundaryLabels = { title: t('shell.error.title'), text: t('shell.error.text'), retryLabel: t('shell.error.retry') }
  return (
    <RegistryContext.Provider value={value}>
      {children}
      {layers.map(layer => (
        <AddonLayer key={layer.id} layer={layer} labels={boundaryLabels} closeLabel={t('shell.layer.close')}
          onClose={() => setLayers(prev => prev.filter(l => l.id !== layer.id))} />
      ))}
      {placePick && (
        <Suspense fallback={null}>
          <PlacePicker
            addonId={placePick.app.id} addonTitle={localizedText(placePick.app, 'title', i18n.language) || placePick.app.id}
            resourceId={placePick.spec.resourceId} purposes={placePick.spec.purposes} current={placePick.spec.current}
            multiple={placePick.spec.multiple} inbox={placePick.spec.inbox} saved={placePick.saved}
            onClose={() => endPlacePick(null)} onPicked={endPlacePick}
          />
        </Suspense>
      )}
      {setupPanel && (
        <Suspense fallback={null}>
          <SetupPanel app={setupPanel.app} role={setupPanel.role} onClose={() => setSetupPanel(null)} onApplied={() => setSetupRevision(n => n + 1)} />
        </Suspense>
      )}
    </RegistryContext.Provider>
  )
}

// Holds something for as long as its children are on screen. `keep` takes it
// and returns the release.
function Keep({ keep, children }) {
  // Once per open layer: a later render brings a new `keep` for the same thing.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => keep(), [])
  return children
}

// The content of a layer. The add-on's render runs here, as a component under
// the boundary of AddonLayer, never during the host's own render: a throw
// draws the contained error card and the host app stays.
function LayerBody({ render, close }) {
  return render({ close })
}

// A dialog or a side panel an add-on asked for. The host owns its lifecycle:
// focus, Escape, the veil and the unmount are the kit's, and the add-on only
// supplies the content.
function AddonLayer({ layer, labels, closeLabel, onClose }) {
  const { spec, kind } = layer
  const close = () => {
    try { spec.onClose?.() } catch { /* an add-on callback never blocks the host closing it */ } finally { onClose() }
  }
  const body = (
    <AddonErrorBoundary labels={labels} closeLabel={closeLabel} onClose={close}>
      <LayerBody render={spec.render} close={close} />
    </AddonErrorBoundary>
  )
  if (kind === 'panel') {
    return <SideSheet title={spec.title} description={spec.description} wide={spec.wide} closeLabel={closeLabel} onClose={close} labelId={`addon-layer-${layer.id}`}>{body}</SideSheet>
  }
  return <Dialog title={spec.title} description={spec.description} wide={spec.wide} closeLabel={closeLabel} onClose={close} labelId={`addon-layer-${layer.id}`}>{body}</Dialog>
}
