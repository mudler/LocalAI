import { scrollBehavior } from '../utils/motion'
import { useState, useEffect, useRef, useCallback, useMemo, Suspense } from 'react'
import { useLocation, useNavigate, useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { apiUrl } from '../utils/basePath'
import { useAuth } from '../context/AuthContext'
import { useBranding, DEFAULT_BRANDING } from '../contexts/BrandingContext'
// eslint-disable-next-line no-unused-vars
import FadeSwap from '../components/FadeSwap'
// eslint-disable-next-line no-unused-vars
import ConfirmDialog from '../components/ConfirmDialog'
// eslint-disable-next-line no-unused-vars
import HomeConnect, { connectBaseUrl, isConnectDismissed } from '../components/HomeConnect'
// eslint-disable-next-line no-unused-vars
import BrandName from '../components/BrandName'
// eslint-disable-next-line no-unused-vars
import ChatComposer from '../components/chat/ChatComposer'
import { useChatEgress } from '../hooks/useChatEgress'
import { useChatDeleted } from '../hooks/useChatDelete'
import { useChatSandboxProfile } from '../hooks/useChatSandboxProfile'
import { useChatHostCommands } from '../hooks/useChatHostCommands'
import { errorKey as sandboxProfileErrorKey } from '../utils/chatSandboxProfile'
import { errorKey as hostCommandsErrorKey } from '../utils/chatHostCommands'
import { useDraftReach } from '../hooks/useChatReach'
import { levelOf } from '../utils/chatReach'
// eslint-disable-next-line no-unused-vars -- used as JSX
import PrivacyControl from '../components/chat/PrivacyControl'
// eslint-disable-next-line no-unused-vars
import { SlashHelpCard } from '../components/chat/CommandCards'
import { parseInvocation } from '../utils/slashCommands'
import { withPluginDraft } from '../utils/chatPlugins'
// eslint-disable-next-line no-unused-vars
import { ReadyLine } from '../components/chat/EmptyChat'
// eslint-disable-next-line no-unused-vars
import ShortcutsRow from '../components/wellknown/ShortcutsRow'
// eslint-disable-next-line no-unused-vars
import ReasoningChips from '../components/chat/ReasoningChips'
import { settingsWithEffort } from '../utils/chatSettings'
import { useSetups } from '../hooks/useSetups'
import { captureSetup, cleanName, isEdited } from '../utils/setups'
// eslint-disable-next-line no-unused-vars
import SetupTabs from '../components/chat/SetupTabs'
// eslint-disable-next-line no-unused-vars
import SetupStatusLine, { SetupReason } from '../components/chat/SetupStatusLine'
// eslint-disable-next-line no-unused-vars
import ManageSetups from '../components/chat/ManageSetups'
import { useChatComposer } from '../hooks/useChatComposer'
import { withLoadedAliases } from '../utils/loadedAliases'
import { liveBlockedReason } from '../hooks/useLive'
// eslint-disable-next-line no-unused-vars
import LiveButton from '../components/chat/LiveButton'
import { useComposerDeparture } from '../hooks/useComposerTransition'
import { useHomeIdle } from '../hooks/useHomeIdle'
import ComposerStage from '../components/home/ComposerStage'
// eslint-disable-next-line no-unused-vars
import HomeMachine from '../components/home/HomeMachine'
// eslint-disable-next-line no-unused-vars
import HomeResume from '../components/home/HomeResume'
// eslint-disable-next-line no-unused-vars
import HomeRecentStrip from '../components/home/HomeRecentStrip'
// eslint-disable-next-line no-unused-vars
import HomeCustomise from '../components/home/HomeCustomise'
// eslint-disable-next-line no-unused-vars
import HomeFirstRun from '../components/home/HomeFirstRun'
// eslint-disable-next-line no-unused-vars
import StarterModels from '../components/StarterModels'
// eslint-disable-next-line no-unused-vars
import HomeWidgets from '../components/wellknown/HomeWidgets'
// eslint-disable-next-line no-unused-vars
import PageAreaHost from '../components/wellknown/PageAreaHost'
// eslint-disable-next-line no-unused-vars
import HomeExamples from '../components/wellknown/HomeExamples'
// eslint-disable-next-line no-unused-vars
import BackgroundLayer from '../components/wellknown/BackgroundLayer'
// eslint-disable-next-line no-unused-vars
import { AssistantAvatar, useIdentity, useUiString } from '../components/wellknown/Identity'
import { useWellKnown } from '../hooks/useWellKnown'
import { useHomeCustomise } from '../hooks/useHomeCustomise'
import { useFlipGlide } from '../hooks/useFlipGlide'
import { usePages } from '../hooks/usePages'
import { resolveSections } from '../utils/homeSections'
import { effectiveLayout } from '../utils/homeCustomise'
import { seenOf } from '../utils/discovery'
import { useResources } from '../hooks/useResources'
import { usePolling } from '../hooks/usePolling'
import { keepIfSame } from '../utils/sameData'
import { useOperations } from '../hooks/useOperations'
import { useAddonHomeCommands } from '../addons/useAddonRegistry'
import { projectHomeCommands } from '../addons/homeCommands'
import { reservedNames, usableSkills } from '../utils/slashCommands'
import { backendControlApi, chatProjectsApi, chatsApi, modelsApi, systemApi, nodesApi } from '../utils/api'
import { addonsNotice } from '../utils/addonsNotice'
import { greetingKey } from '../utils/greeting'
import { resumeItems } from '../utils/homeConversations'
// eslint-disable-next-line no-unused-vars
import Skeleton from '../components/Skeleton'
// eslint-disable-next-line no-unused-vars
import { Button, Callout, LoadError } from '../components/ui'
import { useSetupPage } from '../hooks/useSetupPage'
import { useHubAuth } from '../components/hub/useHubAuth'
import { homeSetupAction, isSetupSkipped, rememberRedirect, skipSetup, wasRedirected } from '../utils/setupPage'
import './home.css'
import Icon from '../components/Icon'
import { idsText, resultParts } from '../utils/remotes'
// eslint-disable-next-line no-unused-vars
import { IncognitoButton, IncognitoNote } from '../components/chat/Incognito'
import { ZERO_RETENTION, incognitoLevels, offeredLevel, rememberIncognitoChat, setIncognitoMarker } from '../utils/incognito'

const DOCS_URL = 'https://localai.io'
const ADDONS_DOCS_URL = 'https://localai.io/features/addons/#turning-the-owner-on-or-off'

function isTyping(el) {
  if (!el) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable
}

// The key the draft of Home is kept under (useChatDrafts): its text survives
// a reload. Chat ids are hex, so it is never one.
const HOME_DRAFT = 'home'

export default function Home() {
  const navigate = useNavigate()
  const { addToast } = useOutletContext()
  const { t, i18n } = useTranslation('home')
  const { t: tw } = useTranslation('workspace')
  const { t: tc } = useTranslation('chats')
  const { t: tch } = useTranslation('chat')
  const { t: tpj } = useTranslation('projects')
  // How the assistant shows itself (persona.json, the headline of home.json)
  // and the text overrides of ui.json.
  const identity = useIdentity()
  const uiString = useUiString()
  // The command list that /help drew under the composer, or null.
  const [help, setHelp] = useState(null)
  const { isAdmin, hasFeature, user } = useAuth()
  const branding = useBranding()
  const { resources } = useResources()
  const { operations } = useOperations()
  const [configuredModels, setConfiguredModels] = useState(null)
  const [modelsFailed, setModelsFailed] = useState(false)
  const configuredModelsRef = useRef(configuredModels)
  configuredModelsRef.current = configuredModels
  // The models in memory, or null while the server has not said: GET /system
  // is for administrators, and nobody else may read it.
  const [loadedModels, setLoadedModels] = useState(null)
  const loadedList = useMemo(() => loadedModels || [], [loadedModels])
  // The panel of the privacy shield under the composer.
  const [privacyOpen, setPrivacyOpen] = useState(false)
  // An old chat address names a model (/app/chats?model=…, /app/chat/<model>)
  // and lands here: the picker starts on it.
  const [searchParams] = useSearchParams()
  // What the chat server says about chats here: whether files (attachments,
  // skills) work, whether chats are kept, the model that reads images.
  const [chatServer, setChatServer] = useState({ files: true, filesReason: '', persistent: true, imageModel: '', incognito: null })
  // The incognito level of the next chat, '' when off. It lives in this
  // component only, and every request carries it while it is on.
  const [incognito, setIncognito] = useState('')
  useEffect(() => {
    setIncognitoMarker(incognito)
    return () => setIncognitoMarker('')
  }, [incognito])
  // The composer is the chat page's (useChatComposer): the draft is Home's,
  // the switches are a draft that goes with the new chat.
  const composer = useChatComposer({
    draftKey: HOME_DRAFT, userId: user?.id, filesOn: chatServer.files && incognito !== ZERO_RETENTION, pluginsOn: chatServer.files, canAgents: hasFeature('agents'),
    initialModel: searchParams.get('model') || '',
  })
  // The sandbox profile and the network of the new chat: picked here, and part
  // of the request that creates it (createChat).
  const sandboxProfile = useChatSandboxProfile(null, 0)
  const hostCommands = useChatHostCommands(null, 0)
  const { draftPick: pickedHostCommands } = hostCommands
  const egress = useChatEgress(null, 0, { model: composer.draftModel, agentId: composer.agentId, profilesApply: Boolean(sandboxProfile.applies) })
  const { draftPick: pickedProfile } = sandboxProfile
  const { draftPick: pickedNetwork } = egress
  const { drafts, effectiveModel: selectedModel, draftModel, agentId, projectId, pulledDraft, switches } = composer
  const { text: message, setText: setMessage, files } = drafts
  // The reasoning effort picked before the chat exists; the new chat gets it
  // as a setting before the first message goes.
  const [draftEffort, setDraftEffort] = useState('')

  // Setups (LocalAI/setups.json): a named model, tool switches and effort that
  // a new chat starts from. The default one is applied once when the list is
  // read; the one the last message was sent with becomes the default. A saved
  // agent decides the chat, so then no setup is applied and the chip is off.
  const setupsOn = hasFeature('chats')
  const setups = useSetups({ enabled: setupsOn })
  const [activeSetupId, setActiveSetupId] = useState('')
  const [missingModel, setMissingModel] = useState(null)
  const [naming, setNaming] = useState(false)
  const [manageOpen, setManageOpen] = useState(false)
  const [settling, setSettling] = useState(false)
  // The switches as the composer showed them once the setup was loaded. A tool
  // the setup names but this server does not list is not in them, so comparing
  // with this (not with the setup's lists) keeps such a setup from being "edited".
  const [baseTools, setBaseTools] = useState(null)
  const setupsRef = useRef(setups)
  setupsRef.current = setups
  const agentPicked = !!composer.pickedAgent
  const activeSetup = !agentPicked ? setups.list.find((s) => s.id === activeSetupId) : undefined

  const applySetup = useCallback((s) => {
    const installed = composer.models.some((m) => m.id === s.model)
    if (installed) {
      composer.setDraftModel(s.model)
      setMissingModel(null)
    } else {
      setMissingModel(s.model ? { model: s.model, kept: selectedModel } : null)
    }
    setDraftEffort(s.effort || '')
    // The lists of the switches are read again after this; until they are, the
    // composer still shows the old ones and must not be called edited.
    setBaseTools(null)
    if (switches.draft) setSettling(true)
    switches.applyDraftTools(s.tools || null)
    setActiveSetupId(s.id)
  }, [composer, selectedModel, switches])

  // The lists answer the load of a setup (switches.listsReady, errors count);
  // the switches they show then are the base of "edited".
  useEffect(() => {
    if (!settling || !switches.listsReady) return
    // A switch changed by hand while the lists were being read is in the
    // choices already: the base is then the setup's own tools, so that change
    // shows as an edit instead of being taken as part of the setup.
    setBaseTools(switches.editsSinceApply() > 0 ? null : { tools: switches.draftSwitches() })
    setSettling(false)
  }, [settling, switches])

  // The model in use when the setup's own is missing may still be chosen (the
  // picker picks one once the list is read): it is the one that stays.
  useEffect(() => {
    if (missingModel && !missingModel.kept && selectedModel) setMissingModel({ ...missingModel, kept: selectedModel })
  }, [missingModel, selectedModel])

  const setupsApplied = useRef(false)
  useEffect(() => {
    if (setupsApplied.current || !setups.available || composer.modelsLoading || composer.models.length === 0) return
    setupsApplied.current = true
    if (searchParams.get('model') || agentPicked) return
    const s = setups.list.find((x) => x.id === setups.defaultId)
    if (s) applySetup(s)
  }, [setups.available, setups.list, setups.defaultId, composer.modelsLoading, composer.models.length, searchParams, agentPicked, applySetup])

  // A kept model that is missing from the installed ones stands for the setup's
  // own while it is still the one in use, so the line is not called edited.
  const keptMissing = !!missingModel && selectedModel === missingModel.kept
  const setupModel = keptMissing ? missingModel.model : selectedModel
  const setupEdited = !!activeSetup && !settling
    && isEdited({ ...activeSetup, tools: baseTools ? baseTools.tools : activeSetup.tools }, { model: setupModel, tools: switches.draftSwitches(), effort: draftEffort })
  // A saved agent decides the tools and the effort of its chat: the switches
  // and the effort a setup put in the draft must not go with it. Edits the
  // person made themselves stay. When the agent is dropped the setup comes back.
  const wasEdited = useRef(false)
  if (!agentPicked) wasEdited.current = setupEdited
  const agentReset = useRef(false)
  const agentBefore = useRef(false)
  useEffect(() => {
    const before = agentBefore.current
    agentBefore.current = agentPicked
    if (agentPicked === before) return
    const own = setups.list.find((x) => x.id === activeSetupId)
    if (agentPicked) {
      // wasEdited is the last value from before the agent: the render of the
      // agent pick does not touch it.
      agentReset.current = !!own && !wasEdited.current
      if (agentReset.current) {
        switches.applyDraftTools(null)
        setDraftEffort('')
      }
    } else if (agentReset.current && own) {
      agentReset.current = false
      applySetup(own)
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps -- only a pick or a drop of the agent runs it
  }, [agentPicked])

  const captureNow = (name, model = setupModel) => captureSetup({ name, model, tools: switches.draftSwitches(), effort: draftEffort })

  useEffect(() => {
    if (!setups.error) return
    addToast(setups.error === 'limit' ? tch('setup.limit') : setups.error, 'error')
  }, [setups.error, addToast, tch])

  const updateSetup = async () => {
    if (!activeSetup) return
    const tools = switches.draftSwitches()
    if (await setups.update(activeSetup.id, captureNow(activeSetup.name))) setBaseTools({ tools })
  }
  // A new setup takes the model in use. Update keeps a setup's own model while
  // it is missing, but a new setup has no model of its own to keep: taking the
  // missing one would give it a model that is not installed from the start.
  const saveSetupAs = async (name) => {
    const saved = await setups.add(captureNow(name, selectedModel))
    if (!saved) return false
    setNaming(false)
    setMissingModel(null)
    setBaseTools({ tools: switches.draftSwitches() })
    setActiveSetupId(saved.id)
    return true
  }
  // After a message went: the first one saves the composer as "My default";
  // later ones make the setup in use the default.
  const rememberRef = useRef(null)
  const rememberSetup = async () => {
    const s = setupsRef.current
    if (!s.available || agentPicked) return
    if (!s.exists) {
      // Only while there is no file: a person who deleted every setup, or an
      // invalid file, is left as it is. The check is made again on the file the
      // write goes on, so a second tab does not add a second one.
      const saved = await s.addFirst(captureNow(tch('setup.defaultName')))
      if (!saved) return
      addToast(tch('setup.savedToast', { name: saved.name }), 'success', undefined, {
        action: { label: tch('setup.rename'), onClick: () => navigate('/app', { state: { manageSetups: true } }) },
      })
    } else if (activeSetup && activeSetup.id !== s.defaultId) {
      await s.setDefault(activeSetup.id)
    }
  }
  rememberRef.current = rememberSetup
  const [sending, setSending] = useState(false)
  const [confirmDialog, setConfirmDialog] = useState(null)
  const [distributedMode, setDistributedMode] = useState(false)
  const [assistantOn, setAssistantOn] = useState(false)
  const [collectionsOn, setCollectionsOn] = useState(false)
  const [clusterData, setClusterData] = useState(null)
  const [loadedOn, setLoadedOn] = useState(null)
  // The element above the grid that takes the layout bar of the widgets.
  const [barSlot, setBarSlot] = useState(null)
  const [connectOpen, setConnectOpen] = useState(false)
  const [connectGone, setConnectGone] = useState(isConnectDismissed)
  const [conversations, setConversations] = useState([])
  // How many chats the server listed, undefined until it answered.
  const [chatCount, setChatCount] = useState(undefined)
  const [chatListRevision, setChatListRevision] = useState(0)
  const textareaRef = useRef(null)
  const composeRef = useRef(null)
  // Send moves the composer into the new chat (useComposerTransition).
  const { depart, stage, begin: beginSend, fail: failSend, handOff } = useComposerDeparture(composeRef)
  const pickerRef = useRef(null)
  const stripRef = useRef(null)
  // /stop asks for the machine overview when the section is off. It shows for
  // this visit only; home.json is not changed.
  const [machineAsked, setMachineAsked] = useState(false)
  const [stopAsked, setStopAsked] = useState(0)
  // Scroll to the strip and focus Stop all once /stop has it on the page.
  useEffect(() => {
    if (!stopAsked) return
    stripRef.current?.scrollIntoView?.({ block: 'nearest', behavior: scrollBehavior() })
    stripRef.current?.querySelector('[data-stop]')?.focus({ preventScroll: true })
  }, [stopAsked])
  const location = useLocation()
  // The Rename action of the toast lands on Home with the sheet open.
  useEffect(() => {
    if (location.state?.manageSetups && setups.available) {
      setManageOpen(true)
      navigate(location.pathname, { replace: true, state: null })
    }
  }, [location, navigate, setups.available])
  // An add-on address opened while add-ons are off on the server lands here
  // (see AddonsShell). The notice
  // says why, and how to get the add-on.
  // The state outlives the cause: a refresh keeps it after add-ons are back, so
  // it is checked against /api/features before it is shown.
  const [addonNotice, setAddonNotice] = useState('')
  const [addonNoticeKind, setAddonNoticeKind] = useState('off')
  const stateAddon = location.state?.addonsOff || ''
  const pathname = location.pathname
  const clearAddonState = useCallback(() => {
    if (stateAddon) navigate(pathname, { replace: true, state: null })
  }, [navigate, pathname, stateAddon])
  const checkAddons = useCallback(async () => {
    if (!stateAddon) return
    let data = null
    try { data = await (await fetch(apiUrl('/api/features'))).json() } catch { /* keep the notice */ }
    const notice = addonsNotice(stateAddon, data)
    setAddonNotice(notice.addon)
    setAddonNoticeKind(notice.kind)
    if (!notice.addon) clearAddonState()
  }, [stateAddon, clearAddonState])
  useEffect(() => { checkAddons() }, [checkAddons])
  const dismissAddonNotice = () => { setAddonNotice(''); clearAddonState() }

  // The setup page of an add-on (utils/setupPage.js). Only administrators are
  // told of one, and only the home page sends them there.
  const { features, featuresLoaded } = useHubAuth()
  const setupPage = useSetupPage(!isAdmin ? false : !featuresLoaded ? null : features.addons !== false, i18n.language)
  // Read once: Home clears its navigation state after it used it.
  const [homeIntent] = useState(() => Boolean(location.search || location.state))
  const [, setSetupSkips] = useState(0)
  const setupAddon = setupPage.setup?.addonId || ''
  const setupAction = homeSetupAction({
    setup: setupPage.setup, intent: homeIntent,
    redirected: wasRedirected(user?.id, setupAddon), skipped: isSetupSkipped(setupAddon),
  })
  useEffect(() => {
    if (setupAction !== 'redirect') return
    rememberRedirect(user?.id, setupAddon)
    // Replaced, so Back does not land here and leave again.
    navigate(setupPage.setup.path, { replace: true })
  }, [setupAction, setupAddon, setupPage.setup, user?.id, navigate])
  const skipSetupPage = () => { skipSetup(setupAddon); setSetupSkips(n => n + 1) }

  // Detect distributed mode.
  useEffect(() => {
    fetch(apiUrl('/api/features'))
      .then(r => r.json())
      .then(data => {
        setDistributedMode(!!data.distributed)
        setAssistantOn(!!data.localai_assistant)
        setCollectionsOn(data.collections !== false)
      })
      .catch(() => {})
  }, [])

  // Poll cluster node data in distributed mode. Visibility-aware + gated on
  // distributedMode so a non-distributed or backgrounded tab makes no calls.
  const fetchCluster = useCallback(async () => {
    try {
      const data = await nodesApi.list()
      const nodes = Array.isArray(data) ? data : []
      const backendNodes = nodes.filter(n => !n.node_type || n.node_type === 'backend')
      const totalVRAM = backendNodes.reduce((sum, n) => sum + (n.total_vram || 0), 0)
      const usedVRAM = backendNodes.reduce((sum, n) => {
        if (n.total_vram && n.available_vram != null) return sum + (n.total_vram - n.available_vram)
        return sum
      }, 0)
      const totalRAM = backendNodes.reduce((sum, n) => sum + (n.total_ram || 0), 0)
      const usedRAM = backendNodes.reduce((sum, n) => {
        if (n.total_ram && n.available_ram != null) return sum + (n.total_ram - n.available_ram)
        return sum
      }, 0)
      const isGPU = totalVRAM > 0
      const healthyCount = backendNodes.filter(n => n.status === 'healthy').length
      const totalCount = backendNodes.length
      const perNode = backendNodes.map(n => {
        const total = isGPU ? (n.total_vram || 0) : (n.total_ram || 0)
        const avail = isGPU ? n.available_vram : n.available_ram
        return {
          id: n.id || n.name,
          name: n.name || n.id,
          total,
          used: total && avail != null ? total - avail : 0,
          healthy: n.status === 'healthy',
        }
      })
      const next = {
        totalMem: isGPU ? totalVRAM : totalRAM,
        usedMem: isGPU ? usedVRAM : usedRAM,
        isGPU,
        healthyCount,
        totalCount,
        nodes: perNode,
      }
      setClusterData(prev => keepIfSame(prev, next))
    } catch { /* one failed poll keeps the last good value on screen */ }
  }, [])
  usePolling(fetchCluster, 5000, { enabled: distributedMode })

  // Which nodes hold each loaded model: loaded_on of the installed models.
  const fetchLoadedOn = useCallback(async () => {
    try {
      const data = await modelsApi.listCapabilities()
      const next = {}
      for (const m of data?.data || []) {
        const names = [...new Set((m.loaded_on || []).map(n => n.node_name).filter(Boolean))]
        if (names.length) next[m.id] = names
      }
      setLoadedOn(prev => keepIfSame(prev, next))
    } catch { /* the rows show no node */ }
  }, [])
  usePolling(fetchLoadedOn, 5000, { enabled: distributedMode && isAdmin })

  // Fetch configured models (to know if any exist) and loaded models (currently running)
  const fetchSystemInfo = useCallback(async () => {
    try {
      const [sysInfo, v1Models] = await Promise.all([
        isAdmin ? systemApi.info().catch(() => null) : null,
        modelsApi.listV1().catch(() => null),
      ])
      if (sysInfo?.loaded_models) {
        setLoadedModels(sysInfo.loaded_models)
      }
      if (v1Models?.data) {
        setConfiguredModels(v1Models.data)
        setModelsFailed(false)
      } else if (configuredModelsRef.current === null) {
        // Nothing answered and there is nothing to show yet. An empty list
        // would read as "no models installed" and send a working install to
        // the first-run steps, so it is an error until a reply arrives.
        setModelsFailed(true)
      }
    } catch {
      if (configuredModelsRef.current === null) setModelsFailed(true)
    }
  }, [isAdmin])

  usePolling(fetchSystemInfo, 5000)

  // A message sent here creates the chat with the chosen model, agent and
  // switches, sends the message with its files and opens the chat. When the
  // message cannot go, the new chat is removed and the draft stays here.
  // A shortcut that sends passes its prompt and leaves the draft as it is.
  // What a message that left for its chat clears on Home, run as Home closes.
  // A reload or a closed tab can come first while the chat page still loads,
  // so leaving the page runs it too: the sent text must not come back.
  const homeCommandRef = useRef(null)
  const sentRef = useRef(null)
  useEffect(() => {
    const run = () => {
      sentRef.current?.()
      sentRef.current = null
    }
    window.addEventListener('pagehide', run)
    return () => {
      window.removeEventListener('pagehide', run)
      run()
    }
  }, [])
  // The new chat of Send and of Live: the chosen model, agent and drafted
  // switches, then the reasoning effort in its settings.
  const createChat = useCallback(async () => {
    // An incognito chat belongs to no project; the marker is on the request.
    const drafted = withPluginDraft(switches.draftSwitches(), composer.plugins?.draftSwitches?.())
    // The profile and the network go with the request, so no other save comes
    // before the message. A pick the server refuses refuses the chat.
    let chat
    try {
      chat = await chatsApi.create(draftModel, undefined, agentId, false, drafted || undefined, incognito ? undefined : (projectId || undefined),
        { sandboxProfile: pickedProfile(), network: pickedNetwork(), hostCommands: pickedHostCommands() })
    } catch (e) {
      const key = sandboxProfileErrorKey(e)
      if (key) throw new Error(tc(`sandboxProfile.${key}`))
      const hostKey = hostCommandsErrorKey(e)
      throw hostKey ? new Error(tc(`hostCommands.${hostKey}`)) : e
    }
    if (incognito) rememberIncognitoChat(chat.id, chat.incognito || incognito)
    // The shared projects picked in the composer are pulled into the new chat.
    if (pulledDraft?.length && !incognito) {
      try {
        await chatProjectsApi.setChatPulled(chat.id, pulledDraft)
        chat.pulled_projects = pulledDraft
      } catch (e) {
        addToast(tpj('toasts.pullFailed', { message: e.message }), 'warning')
      }
    }
    if (draftEffort) {
      const settings = settingsWithEffort(null, draftEffort)
      try {
        await chatsApi.update(chat.id, { settings })
        chat.settings = settings
      } catch (e) {
        addToast(e.message || tch('settings.saveFailed'), 'error')
      }
    }
    return chat
  }, [draftModel, agentId, projectId, pulledDraft, draftEffort, switches, composer.plugins, addToast, tpj, tch, tc, pickedProfile, pickedHostCommands, pickedNetwork, incognito])
  const doSubmit = useCallback(async (override) => {
    const own = typeof override !== 'string'
    let text = (own ? message : override).trim()
    const attached = own ? files : []
    if ((!text && attached.length === 0) || sending) return
    if (own && await homeCommandRef.current?.(text)) return
    // A message typed as a command goes with its skill or saved agent (the
    // drafted switches of the new chat decide which it has).
    const savedGroup = switches.builtins.find(b => b.group === 'saved_agents')
    const subOff = !!switches.builtins.find(b => b.group === 'subagents')?.off
    const inv = own ? parseInvocation(text, { skills: switches.skills, agents: composer.agents, savedAgentsOn: !!savedGroup && !savedGroup.off && !subOff, pluginCommands: composer.plugins?.commands }) : null
    if (inv?.error) {
      addToast(tch(`slash.errors.${inv.error}`, { name: inv.name }), 'warning')
      return
    }
    const command = inv ? { skill: inv.skill, agent: inv.agent } : undefined
    const invoked = inv ? (inv.skill ? { kind: inv.kind === 'command' ? 'command' : 'skill', name: inv.skill } : { kind: 'agent', name: inv.agent.name, id: inv.agent.id }) : undefined
    if (inv) text = inv.text
    if (!selectedModel) {
      addToast(t('input.selectModelToast'), 'warning')
      return
    }
    // One send at a time, even for two Enters in the same frame. The message
    // shows as the first bubble of its chat from here on.
    if (!beginSend({ text })) return
    setSending(true)
    let id = ''
    try {
      const chat = await createChat()
      id = chat.id
      const res = await chatsApi.send(id, text, attached, command)
      rememberRef.current?.().catch(() => {})
      // The chat page draws the message from what is known here, so it opens
      // with the message in it. The draft goes when Home closes: emptied
      // earlier, the box would show its placeholder for a frame on the way.
      sentRef.current = () => {
        if (own) drafts.clear(HOME_DRAFT)
        switches.resetDraft()
      }
      handOff({ chat, text, files: attached, invoked, started: Boolean(res?.started) }, () => navigate(`/app/chats/${encodeURIComponent(id)}`))
    } catch (err) {
      if (id) chatsApi.delete(id).catch(() => {})
      failSend()
      addToast(err.message || tc('errors.send'), 'error')
      setSending(false)
    }
  }, [message, files, sending, selectedModel, composer.agents, composer.plugins, switches, drafts, addToast, navigate, t, tc, tch, beginSend, failSend, handOff, createChat])

  // Live: the chat is created as Send creates it, without a message, and opens
  // with state.live; the chat page starts Live there (Chat.jsx). The text
  // and files typed on Home stay in their draft on purpose (nothing was sent,
  // so nothing is lost); only the drafted switches reset, as they went with
  // the new chat. The click is the gesture the browser
  // needs for the microphone and the voice; the in-app navigation keeps it.
  const goLive = useCallback(async () => {
    if (sending) return
    if (!selectedModel) {
      addToast(t('input.selectModelToast'), 'warning')
      return
    }
    if (!beginSend()) return
    setSending(true)
    try {
      const chat = await createChat()
      rememberRef.current?.().catch(() => {})
      sentRef.current = () => switches.resetDraft()
      navigate(`/app/chats/${encodeURIComponent(chat.id)}`, { state: { live: true } })
    } catch (err) {
      failSend()
      addToast(err.message || tc('errors.send'), 'error')
      setSending(false)
    }
  }, [sending, selectedModel, switches, addToast, navigate, t, tc, beginSend, failSend, createChat])
  const liveReason = liveBlockedReason()
  const liveHome = useMemo(
    () => ({ available: liveReason === '', unavailableReason: liveReason, start: goLive }),
    [liveReason, goLive],
  )

  // An empty new chat on the chosen model. The state marks it as a hand-off:
  // /app/chats opened as a bare address comes back here.
  const openNewChat = useCallback(() => {
    navigate(selectedModel ? `/app/chats?model=${encodeURIComponent(selectedModel)}` : '/app/chats', { state: { newChat: true } })
  }, [navigate, selectedModel])

  // The LocalAI assistant is a chat like any other, started with the management
  // tools. It needs a model; the server refuses anyone but an admin.
  const openAssistantChat = useCallback(async () => {
    if (!selectedModel) {
      addToast(t('assistant.noModel'), 'warning')
      return
    }
    try {
      const conv = await chatsApi.create(selectedModel, t('assistant.chatTitle'), '', true)
      navigate(`/app/chats/${encodeURIComponent(conv.id)}`)
    } catch (err) {
      addToast(t('assistant.startFailed', { message: err.message }), 'error')
    }
  }, [selectedModel, addToast, navigate, t])

  // Where the data of the chat about to be created can go, as the footer of
  // the chat page says it for a new chat.
  const reach = useDraftReach({
    enabled: hasFeature('chats'), model: draftModel, agentId,
    projectId: incognito ? '' : (composer.pickedAgent?.project_id || projectId),
    switches, egress,
  })
  const shield = reach.loaded ? levelOf(reach.failed ? null : reach.reach) : null
  const onReachAction = (action) => {
    if (action.kind === 'model') pickerRef.current?.open()
    else if (action.kind === 'builtin' && action.group) switches.toggleBuiltin(action.group, false)
    else if (action.kind === 'mcp' && action.mcpKey) switches.toggleMCP(action.mcpKey, false)
  }

  const handleStopModel = async (modelName) => {
    setConfirmDialog({
      title: t('stopDialog.title'),
      message: t('stopDialog.message', { model: modelName }),
      confirmLabel: t('stopDialog.confirm', { model: modelName }),
      danger: true,
      onConfirm: async () => {
        setConfirmDialog(null)
        try {
          await backendControlApi.shutdown({ model: modelName })
          addToast(t('stopDialog.stoppedToast', { model: modelName }), 'success')
          setTimeout(fetchSystemInfo, 500)
        } catch (err) {
          addToast(t('stopDialog.stopFailed', { message: err.message }), 'error')
        }
      },
    })
  }

  const handleStopAll = async () => {
    setConfirmDialog({
      title: t('stopDialog.stopAllTitle'),
      message: t('stopDialog.stopAllMessage', { count: loadedList.length }),
      confirmLabel: t('stopDialog.stopAllConfirm'),
      danger: true,
      onConfirm: async () => {
        setConfirmDialog(null)
        try {
          await Promise.all(loadedList.map(m => backendControlApi.shutdown({ model: m.id })))
          addToast(t('stopDialog.allStoppedToast'), 'success')
          setTimeout(fetchSystemInfo, 1000)
        } catch (err) {
          addToast(t('stopDialog.stopFailed', { message: err.message }), 'error')
        }
      },
    })
  }

  // ----- Conversations -----------------------------------------------------

  useChatDeleted(() => setChatListRevision(revision => revision + 1))

  // The newest chats the server keeps. The widget shows five and the resume
  // list shows eight before "Show more", so ask for enough to fill them; the
  // list is best effort, a server without chats leaves the strip empty.
  useEffect(() => {
    let live = true
    chatsApi.list(20, 'chat', 'person').then(r => {
      if (!live) return
      const items = resumeItems(r.conversations)
      setConversations(items)
      setChatCount(items.length)
      setChatServer({ files: r.files !== false, filesReason: r.files_reason || '', persistent: r.persistent !== false, imageModel: r.image_model || '', incognito: r.incognito || null })
    }).catch(() => { if (live) setConversations([]) })
    return () => { live = false }
  }, [chatListRevision])

  const resumeConversation = useCallback((conv) => navigate(`/app/chats/${encodeURIComponent(conv.id)}`), [navigate])
  // home.json: its sections and widgets, which the Customise panel changes
  // (a change shows at once and is saved in the background).
  const chatsOn = hasFeature('chats')
  const homeFile = useWellKnown('home', { enabled: chatsOn })
  const shortcutsFile = useWellKnown('shortcuts', { enabled: chatsOn })
  const customise = useHomeCustomise(homeFile, { onError: (m) => addToast(m, 'error') })
  const homeView = useMemo(() => ({ ...homeFile, doc: customise.doc }), [homeFile, customise.doc])
  const pageList = usePages(chatsOn)
  // The "Make LocalAI yours" examples. A card puts its prompt into the
  // composer and sends nothing; the line under the composer says so.
  const userFile = useWellKnown('user', { enabled: chatsOn })
  const [examplePicked, setExamplePicked] = useState(false)
  const [liveNote, setLiveNote] = useState('')
  const [editLayout, setEditLayout] = useState(0)
  const [addWidget, setAddWidget] = useState(0)
  const [customising, setCustomising] = useState(false)
  const pickExample = useCallback((prompt) => {
    setMessage(prompt)
    setExamplePicked(true)
    setLiveNote(tw('discovery.ex.live'))
    requestAnimationFrame(() => {
      const el = textareaRef.current
      if (!el) return
      el.focus()
      el.setSelectionRange?.(prompt.length, prompt.length)
    })
  }, [tw, setMessage])
  useEffect(() => { if (!message.trim()) setExamplePicked(false) }, [message])
  // A shortcut fills the composer, as on the chat page; one marked send goes
  // at once when a model is chosen.
  const pickShortcut = useCallback((sc) => {
    if (sc.send && selectedModel) { doSubmit(sc.prompt); return }
    setMessage(sc.prompt)
    requestAnimationFrame(() => textareaRef.current?.focus())
  }, [setMessage, selectedModel, doSubmit])
  // The assistant entry of the Customise panel: the prompt goes into the
  // composer, as the one of the shortcuts does, and the person sends it.
  const askAssistant = useCallback(() => {
    setMessage(tw('wellKnown.home.askPrompt'))
    requestAnimationFrame(() => textareaRef.current?.focus())
  }, [setMessage, tw])

  // ----- Derived state -----------------------------------------------------

  const modelsLoading = configuredModels === null && !modelsFailed
  const hasModels = configuredModels === null || configuredModels.length > 0
  const firstRun = configuredModels !== null && configuredModels.length === 0
  const setupsShown = setupsOn && !firstRun && setups.available
  const setupsPending = setupsOn && !firstRun && setups.pending
  const examplesOn = chatsOn && configuredModels !== null && !firstRun
  const homeWithheld = Array.isArray(homeFile.doc?.withheld) && homeFile.doc.withheld.includes('pageArea')
  const pageAreaOff = pageList.pageAreaOn === false || homeWithheld
  const sections = useMemo(() => resolveSections({
    home: customise.doc, shortcutsDoc: shortcutsFile.doc, seen: seenOf(userFile.doc),
    isAdmin, distributed: distributedMode, chatCount, pageAreaOff,
  }), [customise.doc, shortcutsFile.doc, userFile.doc, isAdmin, distributedMode, chatCount, pageAreaOff])
  const recentLayout = effectiveLayout(sections)
  const colRef = useRef(null)
  const flip = useFlipGlide(colRef, `${sections.recent.shown}|${recentLayout}|${sections.machine}|${sections.shortcuts}|${sections.pageArea}|${sections.examples}`)
  const areaRef = customise.doc?.data?.pageArea
  const areaName = typeof areaRef === 'string' ? areaRef : areaRef?.page || ''
  const pageAreaPage = areaName ? (pageList.pages.find(p => p.name === areaName)?.title || areaName) : ''
  const loadedCount = loadedList.length
  // An alias is warm when its target is loaded: the server lists the target only.
  const loadedIds = useMemo(() => withLoadedAliases(new Set(loadedList.map(m => m.id)), composer.models), [loadedList, composer.models])

  // Staging a model onto a worker is the one load this page can see: the
  // operations list reports it. An OOM on a single host surfaces in the chat.
  const stagingOp = operations.find(op => op.taskType === 'staging' && !op.error && !op.isQueued && !op.isDeletion)
  const failedOp = operations.find(op => op.taskType === 'staging' && op.error)

  const addonRegistry = useAddonHomeCommands()
  const addonOptions = { nativeNames: reservedNames(), skillNames: usableSkills(switches.skills).map(s => s.name), language: addonRegistry.language }
  const addonProjection = projectHomeCommands(addonRegistry, addonOptions)
  const addonExamples = addonProjection.commands.filter(c => c.cmd === c.canonical).slice(0, 1).map(c => c.cmd)
  const [addonUnavailable, setAddonUnavailable] = useState(false)
  homeCommandRef.current = async text => {
    const exact = addonProjection.commands.find(c => c.cmd === text)
    if (!exact && !/^\/addon:/.test(text)) return false
    const ok = exact ? await addonRegistry.navigateHomeCommand(exact, addonOptions) : false
    setAddonUnavailable(!ok)
    return true
  }
  const slashContext = useMemo(
    () => ({
      isAdmin, hasModels: hasModels && !firstRun, loadedCount, addonRegistry, hasAddons: hasFeature('addons'), assistantAvailable: assistantOn,
      hasChats: hasFeature('chats'), hasCollections: hasFeature('collections') && collectionsOn,
    }),
    [isAdmin, hasModels, firstRun, loadedCount, addonRegistry, assistantOn, hasFeature, collectionsOn],
  )

  const runAction = useCallback((id, item) => {
    if (item?.addonId) {
      addonRegistry.navigateHomeCommand(item, item.addonOptions || { nativeNames: reservedNames(), skillNames: usableSkills(switches.skills).map(s => s.name) }).then(ok => setAddonUnavailable(!ok))
      return
    }
    switch (id) {
      case 'model': pickerRef.current?.open(); break
      case 'new': openNewChat(); break
      case 'chat': navigate('/app/chats/all'); break
      case 'assistant': openAssistantChat(); break
      case 'gallery': navigate('/app/models'); break
      case 'installed': navigate('/app/models?view=installed'); break
      case 'import': navigate('/app/import-model'); break
      case 'stop':
        setMachineAsked(true)
        setStopAsked(n => n + 1)
        break
      case 'agents': navigate('/app/agents'); break
      case 'mcp': navigate('/app/mcp-connectors'); break
      case 'memory': navigate('/app/collections'); break
      case 'skills': navigate('/app/skills'); break
      case 'apps': navigate('/app/addons'); break
      case 'settings': navigate('/app/settings'); break
      case 'docs': window.open(DOCS_URL, '_blank', 'noopener,noreferrer'); break
      case 'help': setHelp(item || { entries: [], skills: [] }); break
      default: break
    }
  }, [navigate, openNewChat, openAssistantChat, addonRegistry, switches.skills])

  // "/" from anywhere that is not a text field starts a command.
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      if (isTyping(document.activeElement)) return
      const el = textareaRef.current
      if (!el) return
      e.preventDefault()
      setMessage('/')
      el.focus()
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [setMessage])

  const dateLabel = useMemo(
    () => new Intl.DateTimeFormat(i18n.language, { weekday: 'short', day: 'numeric', month: 'short' }).format(new Date()),
    [i18n.language],
  )

  const cluster = distributedMode && clusterData ? clusterData : null
  const hasInput = message.trim().length > 0 || files.length > 0
  const canSend = !!selectedModel && hasInput && !sending
  const sendTitle = !selectedModel ? t('input.selectModelFirst') : t('input.sendMessage')

  // ----- Non-admin, nothing installed -------------------------------------

  // The hint of the empty box: the override of ui.json strings, else the
  // assistant's name when there is one, else the composer's own.
  const ownName = !agentPicked && identity.name
  const homePlaceholder = firstRun
    ? t('input.placeholderFirstRun')
    : selectedModel
      ? uiString('composer.placeholder', ownName ? tw('identity.messageName', { name: identity.name }) : undefined, { model: selectedModel })
      : undefined
  // At rest the box goes through a few example prompts after its own hint.
  // Only the composer's default hint does: a hint the operator wrote, or the
  // assistant's name, stays.
  const idle = useHomeIdle(composeRef, {
    base: !firstRun && selectedModel && !homePlaceholder ? tch('input.placeholderModel', { model: selectedModel }) : '',
    examples: [t('input.examples.summary'), t('input.examples.email'), t('input.examples.explain'), t('input.examples.outline')],
    text: message,
    hasText: hasInput,
    departing: Boolean(depart),
  })

  if (firstRun && !isAdmin) {
    return (
      <div className="home-page">
        <div className="page page--medium">
          <div className="home-wizard">
            <div className="home-wizard-hero">
              <img src={apiUrl(branding.logoUrl)} alt={branding.instanceName} className="home-logo" width="72" height="72" />
              <h1>{t('wizard.noModelsTitle')}</h1>
              <p>{t('wizard.noModelsBody')}</p>
            </div>
            <StarterModels />
            <div className="home-wizard-actions">
              <a className="home-secondary" href={DOCS_URL} target="_blank" rel="noopener noreferrer">
                <Icon name="book" /> {t('quickLinks.documentation')}
              </a>
            </div>
          </div>
          <HomeConnect />
        </div>
      </div>
    )
  }

  // A persona (avatar, name or headline) takes the place of the product mark;
  // the operator's own branding is drawn instead of LocalAI's.
  const ownAvatar = !agentPicked && (identity.avatar || identity.name)
  const persona = ownAvatar || identity.headline
  const horizontal = branding.logoHorizontalUrl !== DEFAULT_BRANDING.logoHorizontalUrl
  const machineShown = !firstRun && !!loadedModels && (!modelsFailed || configuredModels !== null)
  const machineOn = sections.machine || (machineAsked && isAdmin)
  const machineSkeleton = modelsLoading && isAdmin && sections.machine
  const resumeShown = sections.recent.shown && (!firstRun || conversations.length > 0)
  const asStrip = recentLayout === 'strip' && !firstRun && conversations.length > 0
  const resumeList = resumeShown && (asStrip ? (
    <HomeRecentStrip items={conversations} onResume={resumeConversation} onAll={() => navigate('/app/chats/all')} />
  ) : (
    <HomeResume
      items={conversations}
      onResume={resumeConversation}
      onAll={() => navigate('/app/chats/all')}
      emptyHint={(
        <div className="home-examples" aria-label={t('jump.examples')}>
          {(isAdmin ? ['/gallery', '/import'] : []).concat(addonExamples).map(c => (
            <code key={c}>{c}</code>
          ))}
        </div>
      )}
    />
  ))

  return (
    <div className="home-page" data-depart={depart || undefined} data-customising={customising ? '' : undefined}>
      <BackgroundLayer bgKey="homeBackground" testId="home-bg" />
      {chatsOn && !firstRun && (
        <HomeCustomise
          sections={sections} home={customise.doc} isAdmin={isAdmin} pageAreaOff={pageAreaOff} pageAreaPage={pageAreaPage}
          filesOn={chatServer.files} commit={customise.commit} capture={flip.capture} onOpenChange={setCustomising}
          onEditLayout={() => setEditLayout(n => n + 1)} onAddWidget={() => setAddWidget(n => n + 1)} onAsk={askAssistant}
          onError={(m) => addToast(m, 'error')}
        />
      )}
      <ComposerStage stage={stage} />
      <div className="page page--medium">
        <div className="home-col" ref={colRef}>
          <header className="home-header">
            {persona ? (ownAvatar && (
              <FadeSwap sig={`p|${identity.avatar || ''}|${identity.name || ''}`} className="home-brand home-brand--persona">
                <AssistantAvatar avatar={identity.avatar} name={identity.name} size="md" testId="home-assistant-avatar" />
                {identity.name && <span className="home-brand__name">{identity.name}</span>}
              </FadeSwap>
            )) : (
              <FadeSwap sig={`b|${branding.logoUrl}|${branding.logoHorizontalUrl}|${branding.instanceName}`} className="home-brand" data-testid="home-brand">
                {horizontal ? (
                  <img className="home-brand__wide" width="240" height="64" src={apiUrl(branding.logoHorizontalUrl)} alt={branding.instanceName} />
                ) : (
                  <>
                    <img className="home-brand__mark" width="40" height="40" src={apiUrl(branding.logoUrl)} alt="" data-brand-default={branding.logoUrl === DEFAULT_BRANDING.logoUrl ? '' : undefined} />
                    <span className="home-brand__name"><BrandName /></span>
                  </>
                )}
              </FadeSwap>
            )}
            <div className="home-header__line" data-persona={persona ? 'true' : undefined}>
              <FadeSwap as="h1" sig={identity.headline || ''} className="home-greeting" data-testid="home-headline">{identity.headline || t(`greeting.${greetingKey()}`)}</FadeSwap>
              <span className="home-date">{dateLabel}</span>
            </div>
          </header>

          <div className="home-compose" ref={composeRef}>
            {/* The notices stay above the tabs, which sit on the card. */}
            {!chatServer.persistent && <p className="cx-notice" role="note">{tc('memoryNotice')}</p>}
            {!chatServer.files && <p className="cx-notice" role="note">{chatServer.filesReason || tc('attach.off')}</p>}
            {setupsPending && <div className="setup-tabs setup-tabs--pending" aria-hidden="true" />}
            {setupsShown && (
              <SetupTabs
                list={setups.list}
                activeId={activeSetup?.id || ''}
                edited={setupEdited}
                missing={keptMissing}
                inactiveReason={agentPicked ? tch('setup.agentReason') : ''}
                reasonId="setup-chip-reason"
                onPick={(s) => { setNaming(false); applySetup(s) }}
                onSaveAs={() => setNaming(true)}
                onManage={() => setManageOpen(true)}
              />
            )}
            <ChatComposer
              composer={composer}
              sandboxProfile={sandboxProfile}
              hostCommands={hostCommands}
              egress={egress}
              filesOn={chatServer.files && incognito !== ZERO_RETENTION}
              loadedIds={loadedIds}
              imageModel={chatServer.imageModel}
              pickerRef={pickerRef}
              chips={<ReasoningChips effort={draftEffort} onEffort={setDraftEffort} />}
              incognito={incognito}
              pickerDisabled={firstRun}
              pickerPlaceholder={firstRun ? t('picker.noneSelected') : undefined}
              onDictateError={(m) => addToast(m, 'error')}
              live={<LiveButton live={liveHome} />}
              mode={(
                <IncognitoButton
                  levels={incognitoLevels(chatServer.incognito)}
                  level={incognito}
                  onChange={(l) => setIncognito(l ? offeredLevel(chatServer.incognito, l) : '')}
                />
              )}
              privacy={draftModel && hasFeature('chats') ? (
                <PrivacyControl variant="icon" level={shield} reasons={reach.failed ? [] : reach.reach?.reasons || []} open={privacyOpen} setOpen={setPrivacyOpen} onAction={onReachAction} />
              ) : null}
              onSubmit={doSubmit}
              canSend={canSend}
              sending={sending}
              sendTitle={sendTitle}
              textareaRef={textareaRef}
              placeholder={idle.placeholder || homePlaceholder}
              slashSurface="home"
              slashContext={slashContext}
              onRunAction={runAction}
              strictEnter
              textareaTestId="home-input"
              sendTestId="home-send"
            />
            <IncognitoNote level={incognito} />
            {isAdmin && addonProjection.diagnostics.length > 0 && (
              <details data-testid="addon-command-diagnostics">
                <summary>{t('slash.commandDiagnostics')}</summary>
                <pre>{JSON.stringify(addonProjection.diagnostics, null, 2)}</pre>
              </details>
            )}
            {addonUnavailable && <Callout tone="info" role="status">{t('notice.appUnavailable')}</Callout>}
            {help && <SlashHelpCard entries={help.entries} skills={help.skills} onClose={() => setHelp(null)} />}
            {/* A loaded model says nothing: only a cold or missing one, or an edited setup, does. */}
            <div className="home-status">
              <div className="home-status__line">
                {setupsShown && !agentPicked && (naming || (activeSetup && setupEdited) || keptMissing) ? (
                  <SetupStatusLine
                    active={activeSetup || null}
                    edited={setupEdited}
                    warning={keptMissing ? tch('setup.modelMissing', { model: missingModel.model }) : ''}
                    naming={naming}
                    onUpdate={updateSetup}
                    onStartNaming={() => setNaming(true)}
                    onCancelNaming={() => setNaming(false)}
                    onSaveAs={(name) => saveSetupAs(cleanName(name))}
                    onReset={() => activeSetup && applySetup(activeSetup)}
                  />
                ) : (!firstRun && !loadedIds.has(selectedModel) && <ReadyLine model={selectedModel} warm={false} />)}
              </div>
            </div>
            {setupsShown && agentPicked && (
              <SetupReason
                id="setup-chip-reason"
                text={tch('setup.agentReason')}
                onManage={setups.list.length > 0 ? () => setManageOpen(true) : undefined}
              />
            )}
            {manageOpen && setupsShown && (
              <ManageSetups
                list={setups.list}
                defaultId={setups.defaultId}
                onClose={() => setManageOpen(false)}
                onRename={setups.rename}
                onRemove={async (id) => {
                  const res = await setups.remove(id)
                  if (res && id === activeSetupId) setActiveSetupId('')
                  return res
                }}
                onMove={setups.move}
                onSetDefault={setups.setDefault}
              />
            )}
            {examplePicked && (
              <p className="wk-ex__hint" data-testid="home-example-hint">
                <Icon name="info" /> {tw('discovery.ex.inComposer')}
              </p>
            )}
            <span className="sr-only" aria-live="polite">{liveNote}</span>
          </div>

          {chatsOn && !firstRun && sections.shortcuts && (
            <ShortcutsRow quiet editable={false} filesOn={chatServer.files} onPick={pickShortcut} />
          )}

          <div className="home-below">
            {(setupAction === 'unavailable' || setupAction === 'unfinished') && (
              <Callout
                tone={setupAction === 'unavailable' ? 'warn' : 'info'} role="note" testId="home-setup-notice"
                title={t(setupAction === 'unavailable' ? 'notice.setupDownTitle' : 'notice.setupOpenTitle')}
                actions={(
                  <>
                    {setupAction === 'unavailable'
                      ? <Button size="sm" onClick={setupPage.refresh}>{t('notice.setupRetry')}</Button>
                      : <Button size="sm" onClick={() => navigate(setupPage.setup.path)}>{t('notice.setupContinue')}</Button>}
                    {setupAction === 'unavailable' && <Button size="sm" onClick={() => navigate('/app/addons')}>{t('notice.setupAddons')}</Button>}
                    <Button size="sm" variant="ghost" onClick={skipSetupPage}>{t('notice.setupSkip')}</Button>
                  </>
                )}
              >
                {t(setupAction === 'unavailable' ? 'notice.setupDownBody' : 'notice.setupOpenBody', { name: setupPage.name })}
              </Callout>
            )}

            {addonNotice && (
              <Callout
                tone="info" icon="puzzle" role="note" testId="home-addons-off"
                title={t(addonNoticeKind === 'unreachable' ? 'notice.addonsDownTitle' : 'notice.addonsOffTitle')}
                actions={(
                  <>
                    {addonNoticeKind === 'unreachable'
                      ? <Button size="sm" onClick={checkAddons}>{t('notice.addonsRetry')}</Button>
                      : <Button size="sm" href={ADDONS_DOCS_URL} target="_blank" rel="noopener noreferrer">{t('notice.addonsDocs')}</Button>}
                    <Button size="sm" variant="ghost" onClick={dismissAddonNotice}>{t('notice.dismiss')}</Button>
                  </>
                )}
              >
                {addonNoticeKind === 'unreachable'
                  ? t('notice.addonsDownBody', { name: t('notice.thisPage') })
                  : t(isAdmin ? 'notice.addonsOffAdmin' : 'notice.addonsOffReader', { name: t('notice.thisPage') })}
              </Callout>
            )}

            {modelsFailed && configuredModels === null && (
              <LoadError title={`${t('notice.loadFailedTitle')}.`} nothingChanged={false} onRetry={fetchSystemInfo} testId="home-load-error">
                {t('notice.loadFailedBody')}
              </LoadError>
            )}

            {failedOp && (
              <Callout
                tone="error" role="alert" testId="home-staging-error" className="home-staging"
                title={t('notice.stagingFailedTitle', { name: failedOp.name || failedOp.id })}
                actions={<Button size="sm" onClick={() => navigate('/app/changes?tab=history')}>{t('notice.openActivity')}</Button>}
              >
                {failedOp.nodeName ? t('notice.stagingFailedBodyNode', { node: failedOp.nodeName }) : t('notice.stagingFailedBody')}
                <details className="home-staging__details">
                  <summary>{t('notice.details')}</summary>
                  <pre>{failedOp.error}</pre>
                </details>
              </Callout>
            )}

          </div>

          {/* The page area of home.json: a page below the composer, under a strip
              the shell draws. A failure of the page replaces only this area. */}
          {chatsOn && !firstRun && (sections.pageArea || pageAreaOff) && (
            <Suspense fallback={null}>
              <PageAreaHost wk={homeView} />
            </Suspense>
          )}

          {/* The grid: jump back in, the machine, the user's widgets, then the
              examples. The first-run guide takes its place. */}
          <div className="home-gridarea">
            <div ref={setBarSlot} className="home-gridarea__bar" />
            <div className="home-bento" data-layout={recentLayout}>
              {!firstRun && resumeList}
              {((machineOn && (machineShown || machineSkeleton)) || firstRun) && (
                <div ref={stripRef} className="home-bento__machine" data-flip="machine">
                  {machineSkeleton ? (
                    <div className="home-strip home-strip--skeleton" aria-hidden="true" data-testid="home-strip-skeleton">
                      <Skeleton variant="line" width="60%" />
                    </div>
                  ) : firstRun ? (
                    <p className="home-strip--idle" data-testid="home-strip-idle">
                      <span className="home-dot home-dot--cold" aria-hidden="true" />
                      <span>{t('strip.firstRun')}</span>
                    </p>
                  ) : (
                    <HomeMachine
                      models={loadedModels}
                      loadedOn={loadedOn}
                      resources={resources}
                      cluster={cluster}
                      stagingOp={stagingOp}
                      failedOp={failedOp}
                      onStop={handleStopModel}
                      onStopAll={handleStopAll}
                    />
                  )}
                </div>
              )}
            </div>
            {chatsOn && !firstRun && (
              <Suspense fallback={null}>
                <HomeWidgets wk={homeView} conversations={conversations} onResume={resumeConversation} showBar={false} editRequest={editLayout} addRequest={addWidget} barSlot={barSlot} />
              </Suspense>
            )}
            {/* The examples read the pages strings, which load when they first
                show. Their own boundary keeps that wait to them: without it the
                route's boundary hides all of Home, and the composer loses the
                focus and what was typed meanwhile. */}
            {examplesOn && sections.examples && (
              <Suspense fallback={null}>
                <HomeExamples
                  enabled={examplesOn}
                  forced={sections.source.examples === 'explicit'}
                  name={userFile.doc?.data?.name || user?.name || ''}
                  onPick={pickExample}
                  addToast={addToast}
                />
              </Suspense>
            )}
          </div>

          {/* The first-run guide waits to learn of a setup page, which takes its place. */}
          {firstRun && !setupPage.checking && setupAction !== 'redirect' && (
            <div className="home-first">
              <HomeFirstRun
                addToast={addToast}
                onInstallStarted={fetchSystemInfo}
                onGallery={() => navigate('/app/models')}
                onImport={() => navigate('/app/import-model')}
                onRemoteDone={(result) => {
                  // The models exist now, so reading them again ends first run:
                  // the guide gives way to the page with its model picker.
                  const { created, skipped } = resultParts(result)
                  addToast?.(t('remoteSetup.done', { name: result?.remote?.name || '', count: created.length }), 'success')
                  if (skipped.length > 0) addToast?.(`${t('remoteSetup.skipped', { count: skipped.length })} ${idsText(skipped)}`, 'warning')
                  fetchSystemInfo()
                }}
              />
            </div>
          )}

          {firstRun && resumeList}

          <div className="home-libline" data-testid="home-library">
            <span>{t('library.label')}</span>
            {chatsOn && !sections.recent.shown && (
              <button type="button" className="home-ghost" onClick={() => navigate('/app/chats/all')} data-testid="home-all-chats">
                {t('jump.allChats')}
              </button>
            )}
            {isAdmin && (
              <>
                {assistantOn && !firstRun && (
                  <button type="button" className="home-ghost" data-testid="home-assistant" title={t('assistant.description')} onClick={openAssistantChat}>
                    {t('assistant.title')} <code>/assistant</code>
                  </button>
                )}
                <button type="button" className="home-ghost" onClick={() => navigate('/app/models')}>
                  {t('quickLinks.browseGallery')} <code>/gallery</code>
                </button>
                <button type="button" className="home-ghost" onClick={() => navigate('/app/models?view=installed')}>
                  {t('quickLinks.installedModels')}
                  {configuredModels && <code>{configuredModels.length}</code>}
                </button>
                <button type="button" className="home-ghost" onClick={() => navigate('/app/import-model')}>
                  {t('quickLinks.importModel')} <code>/import</code>
                </button>
              </>
            )}
            {!connectGone && (
              <button
                type="button" className="home-ghost" data-testid="home-connect-toggle" aria-expanded={connectOpen} aria-controls="home-connect"
                title={connectBaseUrl()} onClick={() => setConnectOpen(v => !v)}
              >
                {t('library.connect')}
              </button>
            )}
            <a className="home-ghost" href={DOCS_URL} target="_blank" rel="noopener noreferrer">
              {t('quickLinks.documentation')} <code>/docs</code>
            </a>
          </div>

          {connectOpen && !connectGone && <HomeConnect embedded onDismiss={() => setConnectGone(true)} />}
        </div>
      </div>

      <ConfirmDialog
        open={!!confirmDialog}
        title={confirmDialog?.title}
        message={confirmDialog?.message}
        confirmLabel={confirmDialog?.confirmLabel}
        danger={confirmDialog?.danger}
        onConfirm={confirmDialog?.onConfirm}
        onCancel={() => setConfirmDialog(null)}
      />
    </div>
  )
}
