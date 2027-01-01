import { scrollBehavior } from '../utils/motion'
import { Fragment, useState, useEffect, useRef, useMemo, useCallback } from 'react'
import { useParams, useNavigate, useOutletContext, useSearchParams, useLocation } from 'react-router-dom'
import YAML from 'yaml'
import { isUnsetContextSize } from '../utils/contextDefaults'
import { modelsApi } from '../utils/api'
import { waitForImportJob as waitForJob } from '../utils/importJob'
import { apiUrl } from '../utils/basePath'
import { useConfigMetadata } from '../hooks/useConfigMetadata'
import { useVramEstimate } from '../hooks/useVramEstimate'
import PageLoading from '../components/PageLoading'
import CodeEditor from '../components/CodeEditor'
import FieldBrowser from '../components/FieldBrowser'
import ConfigFieldRenderer from '../components/ConfigFieldRenderer'
import ProxyVisionSwitch from '../components/ProxyVisionSwitch'
import { FormContextProvider } from '../contexts/FormContext'
import TemplateSelector from '../components/TemplateSelector'
import { ModelFailoverStatus } from '../components/FailoverChainStatus'
import { isRemoteModel } from '../utils/sound'
// eslint-disable-next-line no-unused-vars
import EngineRuntimeSection from '../components/models/engine/EngineRuntimeSection'
import { refreshLoadedModels, useLoadedModel, watchLoadedModel } from '../hooks/useLoadedModel'
import { useEngineForBackend, useEngineSchema } from '../hooks/useEngineSettings'
import { useAuth } from '../context/AuthContext'
import MODEL_TEMPLATES from '../utils/modelTemplates'
import { restoreState } from '../utils/originalConfig'
import { useTranslation } from 'react-i18next'
import Icon from '../components/Icon'
import { Button, Callout, EmptyState } from '../components/ui'
import ConfirmDialog from '../components/ConfirmDialog'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'

const SECTION_ICONS = {
  general: 'settings', llm: 'cpu', parameters: 'sliders',
  templates: 'file-code', functions: 'wrench', reasoning: 'brain',
  diffusers: 'image', tts: 'volume', pipeline: 'git-branch',
  grpc: 'server', agent: 'robot', mcp: 'plug', router: 'route', proxy: 'cloud',
  mitm: 'user-secret', pii: 'user-shield', failover: 'shuffle', other: 'more',
}


// flattenConfig turns a parsed YAML config into a flat { 'a.b.c': value }
// map keyed by the same dotted paths the field registry uses. leafPaths is
// the set of registered schema leaf paths: recursion STOPS at any of them so
// a map-typed field (e.g. pii_detection.entity_actions, a {GROUP: action}
// object) is stored whole at its own path. Without this guard a map's value
// was scattered into `pii_detection.entity_actions.SSN` etc. — paths that
// match no registered field — so the editor rendered neither the field nor
// its values, hiding per-entity policy like SSN→block from the operator.
// A key that holds null is unset (that is how a removed field is stored), so it
// does not come back as a field.
function flattenConfig(obj, leafPaths, prefix = '') {
  const result = {}
  if (!obj || typeof obj !== 'object') return result
  for (const [key, val] of Object.entries(obj)) {
    const path = prefix ? `${prefix}.${key}` : key
    if (val === null) continue
    if (leafPaths && leafPaths.has(path)) {
      result[path] = val
    } else if (val !== null && typeof val === 'object' && !Array.isArray(val)) {
      Object.assign(result, flattenConfig(val, leafPaths, path))
    } else {
      result[path] = val
    }
  }
  return result
}

function unflattenConfig(flat) {
  const result = Object.create(null)
  for (const [path, val] of Object.entries(flat)) {
    const keys = path.split('.')
    let obj = result
    for (let i = 0; i < keys.length - 1; i++) {
      if (!obj[keys[i]]) obj[keys[i]] = Object.create(null)
      obj = obj[keys[i]]
    }
    obj[keys[keys.length - 1]] = val
  }
  return result
}

function defaultForType(uiType) {
  switch (uiType) {
    case 'bool': return false
    case 'int': case 'float': return 0
    case '[]string': return []
    case 'map': return {}
    case 'object': return {}
    default: return ''
  }
}

// A value of the restore confirmation, as YAML writes it.
function ConfigValue({ change, side, absent }) {
  if (!(side in change)) return <span className="text-muted">{absent}</span>
  const value = change[side]
  return <code className="me-restore__value">{typeof value === 'string' && value !== '' ? value : YAML.stringify(value).trimEnd()}</code>
}

export default function ModelEditor() {
  const { t } = useTranslation('modelEditor')
  const { t: tModels } = useTranslation('models')
  const { t: tCommon } = useTranslation('common')
  const { name } = useParams()
  const [searchParams] = useSearchParams()
  const navigate = useNavigate()
  const location = useLocation()
  // Where the Back button returns to. Set by whichever page linked here (see
  // utils/editorNav); falls back to the historical defaults for direct visits.
  const backState = location.state && location.state.from ? location.state : null
  const { addToast } = useOutletContext()
  const { sections, fields, loading: metaLoading, error: metaError } = useConfigMetadata()
  const { isAdmin } = useAuth()

  // Registered schema leaf paths. flattenConfig stops recursing at these so
  // map-typed fields (e.g. pii_detection.entity_actions) bind as a whole
  // object to their registered editor instead of vanishing into sub-paths.
  const leafPaths = useMemo(() => new Set(fields.map(f => f.path)), [fields])

  // The parsed (not-yet-flattened) config loaded from the server. Flattening
  // is deferred to a separate effect keyed on leafPaths so the schema metadata
  // can arrive after the config without a fetch race re-clobbering values.
  const [loadedConfig, setLoadedConfig] = useState(null)

  const isCreateMode = !name
  const [selectedTemplate, setSelectedTemplate] = useState(null)

  const [tab, setTab] = useState('interactive') // 'interactive' | 'yaml'
  const [yamlText, setYamlText] = useState('')
  const [savedYamlText, setSavedYamlText] = useState('')
  const [values, setValues] = useState({})
  const [initialValues, setInitialValues] = useState({})
  const [selectedPaths, setSelectedPaths] = useState(new Set())
  const proxyOAuth = selectedPaths.has('proxy.oauth') && !!values['proxy.oauth']
  // OAuth owns the wire format. Excluding mode here also makes the editor
  // delete a saved mode in the same PATCH and restores it if OAuth is undone.
  const activeFieldPaths = useMemo(() => {
    if (!proxyOAuth || !selectedPaths.has('proxy.mode')) return selectedPaths
    const active = new Set(selectedPaths)
    active.delete('proxy.mode')
    return active
  }, [selectedPaths, proxyOAuth])
  const [collapsedSections, setCollapsedSections] = useState(new Set())
  const [configLoading, setConfigLoading] = useState(!isCreateMode)
  const [saving, setSaving] = useState(false)
  const [activeSection, setActiveSection] = useState(null)
  const [tabSwitchWarning, setTabSwitchWarning] = useState(false)
  // Fields whose text does not parse. The form still holds the last value that
  // did, so a save would write that one.
  const [invalidPaths, setInvalidPaths] = useState(new Set())
  const [confirmDiscard, setConfirmDiscard] = useState(false)
  // False while a Runtime tuning field holds text that does not validate.
  const [runtimeValid, setRuntimeValid] = useState(true)

  // The last answer of the edit endpoint, for what a restore would change.
  const [serverConfig, setServerConfig] = useState(null)
  const restore = useMemo(() => restoreState(serverConfig), [serverConfig])
  // The restore that waits for a confirmation: { original, changes }.
  const [pendingRestore, setPendingRestore] = useState(null)
  const [checkingRestore, setCheckingRestore] = useState(false)
  // Counts the restores: a new form drops the text a field still holds.
  const [formVersion, setFormVersion] = useState(0)

  const sectionRefs = useRef({})

  // Stops the wait for a queued import when the editor unmounts. Created in
  // the effect as well so a StrictMode remount gets a live controller.
  const importAbortRef = useRef(new AbortController())
  useEffect(() => {
    importAbortRef.current = new AbortController()
    return () => importAbortRef.current.abort()
  }, [])

  const vramEstimate = useVramEstimate({
    model: isRemoteModel(values) ? undefined : name,
    contextSize: values['context_size'],
    gpuLayers: values['gpu_layers'],
  })

  const handleSelectTemplate = useCallback((template) => {
    setSelectedTemplate(template)
    const flat = { ...template.fields }
    setValues(flat)
    setInitialValues({})
    setSelectedPaths(new Set(Object.keys(flat)))
  }, [])

  // Auto-select template from URL query param (e.g. ?template=pipeline)
  useEffect(() => {
    if (!isCreateMode) return
    const templateId = searchParams.get('template')
    if (templateId) {
      const t = MODEL_TEMPLATES.find(t => t.id === templateId)
      if (t) handleSelectTemplate(t)
    }
  }, [isCreateMode, searchParams, handleSelectTemplate])

  // Load raw YAML config (edit mode only). This only fetches + parses; the
  // flatten-into-form-values step is the separate effect below so it can
  // re-run when the schema metadata (leafPaths) resolves without re-fetching.
  useEffect(() => {
    if (!name) return
    modelsApi.getEditConfig(name)
      .then(data => {
        const raw = data?.config || ''
        setServerConfig(data)
        setYamlText(raw)
        setSavedYamlText(raw)
        try {
          setLoadedConfig(YAML.parse(raw) || {})
        } catch {
          setLoadedConfig({})
        }
      })
      .catch(err => addToast(`Failed to load config: ${err.message}`, 'error'))
      .finally(() => setConfigLoading(false))
  }, [name, addToast])

  // Flatten the loaded config into form values. Keyed on leafPaths so a late
  // schema-metadata resolution re-flattens (keeping map fields whole) WITHOUT
  // re-fetching — avoiding a two-fetch race that could clobber values. Only
  // fires on (re)load: loadedConfig changes per model, leafPaths is stable
  // once metadata is in, so this never stomps in-progress edits.
  useEffect(() => {
    if (loadedConfig === null) return
    const flat = flattenConfig(loadedConfig, leafPaths)
    setValues(flat)
    setInitialValues(structuredClone(flat))
    setSelectedPaths(new Set(Object.keys(flat)))
  }, [loadedConfig, leafPaths])

  // Runtime tuning is drawn for a saved model whose backend an engine of the
  // server serves (GET /api/engines?backend=).
  const runtimeEngine = useEngineForBackend(values['backend'], !isCreateMode).engine
  const showRuntime = !isCreateMode && Boolean(runtimeEngine)
  const runtimeState = useEngineSchema(runtimeEngine?.id)
  // Filter the form and field browser only. Saving and YAML still use all keys,
  // and the ordinary controls remain available if the engine schema fails.
  const formFields = useMemo(() => {
    const available = proxyOAuth ? fields.filter(f => f.path !== 'proxy.mode') : fields
    if (!showRuntime || !runtimeState.schema) return available
    const keys = new Set(runtimeState.schema.items.map(item => item.key))
    return available.filter(({ path }) => !(['context_size', 'gpu_layers'].includes(path) && keys.has(path)))
  }, [fields, showRuntime, runtimeState.schema, proxyOAuth])

  // Build field lookup
  const fieldsByPath = useMemo(() => {
    const map = {}
    for (const f of formFields) map[f.path] = f
    return map
  }, [formFields])

  // Sections with active fields
  const activeSections = useMemo(() => {
    const sectionSet = new Set()
    for (const path of activeFieldPaths) {
      if (isCreateMode && path === 'name') continue
      const field = fieldsByPath[path]
      if (field) sectionSet.add(field.section)
    }
    return sections
      .filter(s => sectionSet.has(s.id))
      .sort((a, b) => a.order - b.order)
  }, [sections, activeFieldPaths, fieldsByPath, isCreateMode])

  // Fields per section (skip 'name' in create mode — it has a dedicated input)
  const fieldsBySection = useMemo(() => {
    const result = {}
    for (const path of activeFieldPaths) {
      if (isCreateMode && path === 'name') continue
      const field = fieldsByPath[path]
      if (!field) continue
      if (!result[field.section]) result[field.section] = []
      result[field.section].push(field)
    }
    for (const arr of Object.values(result)) {
      arr.sort((a, b) => a.order - b.order)
    }
    return result
  }, [activeFieldPaths, fieldsByPath, isCreateMode])

  const railSections = useMemo(() => showRuntime
    ? [{ id: 'runtime' }, ...activeSections]
    : activeSections, [showRuntime, activeSections])

  // Scroll tracking — the editor used to have its own overflow:auto pane
  // and listened to that container's scroll; the pane has been removed so
  // small screens don't have the global footer always clipping into the
  // form. Scrolling now happens at the window level, and the anchor for
  // "which section is at the top" is a fixed viewport offset (the sticky
  // sidebar sits roughly at the top of the editor area).
  useEffect(() => {
    if (tab !== 'interactive') return
    const onScroll = () => {
      const anchorY = 80 // viewport px below which a section is "active"
      let closest = railSections[0]?.id
      let closestDist = Infinity
      for (const s of railSections) {
        const el = sectionRefs.current[s.id]
        if (el) {
          const dist = Math.abs(el.getBoundingClientRect().top - anchorY)
          if (dist < closestDist) { closestDist = dist; closest = s.id }
        }
      }
      setActiveSection(closest ?? null)
    }
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [railSections, configLoading, metaLoading, tab])

  const scrollTo = (id) => {
    setActiveSection(id)
    sectionRefs.current[id]?.scrollIntoView({ behavior: scrollBehavior(), block: 'start' })
  }

  // Saved keys that are no longer in the form. A patch only merges what it is
  // given, so each has to be sent as null for the file to lose it.
  const removedPaths = useMemo(
    () => Object.keys(initialValues).filter(p => !activeFieldPaths.has(p)),
    [initialValues, activeFieldPaths])

  const interactiveDirty = useMemo(() => {
    if (isCreateMode) return activeFieldPaths.size > 0
    return invalidPaths.size > 0 || removedPaths.length > 0 ||
      JSON.stringify(values) !== JSON.stringify(initialValues) ||
      [...activeFieldPaths].some(p => !(p in initialValues))
  }, [isCreateMode, values, initialValues, activeFieldPaths, removedPaths, invalidPaths])

  const yamlDirty = useMemo(() => {
    if (isCreateMode) return yamlText.trim().length > 0
    return yamlText !== savedYamlText
  }, [isCreateMode, yamlText, savedYamlText])

  const isDirty = tab === 'interactive' ? interactiveDirty : yamlDirty
  const blockedByRuntime = tab === 'interactive' && showRuntime && !runtimeValid
  const invalidFields = tab === 'interactive' ? [...invalidPaths] : []

  // Choosing a template fills the form, which is nothing to lose yet.
  const createDirty = useMemo(() => {
    if (!isCreateMode) return false
    if (tab === 'yaml' && yamlText.trim()) return true
    const start = selectedTemplate?.fields || {}
    const same = p => JSON.stringify(values[p]) === JSON.stringify(start[p])
    return invalidPaths.size > 0 || !same('name') ||
      activeFieldPaths.size !== Object.keys(start).length || ![...activeFieldPaths].every(same)
  }, [isCreateMode, tab, yamlText, selectedTemplate, values, activeFieldPaths, invalidPaths])

  // Saving a model's configuration unloads it, so say that while it runs.
  const running = useLoadedModel(isCreateMode ? undefined : name).status === 'loaded'
  useEffect(() => {
    if (!isCreateMode && isDirty) refreshLoadedModels()
  }, [isCreateMode, isDirty])

  const reportInvalid = useCallback((path, invalid) => {
    setInvalidPaths(prev => {
      if (prev.has(path) === invalid) return prev
      const next = new Set(prev)
      if (invalid) next.add(path)
      else next.delete(path)
      return next
    })
  }, [])

  const vramAnnotation = useMemo(() => {
    if (isCreateMode) return null
    if (vramEstimate.loading) {
      return (
        <div className="text-meta mt-xs">
          <Icon name="spinner" spin className="icon-before" />
          Estimating VRAM...
        </div>
      )
    }
    if (vramEstimate.vramDisplay) {
      return (
        <div className="text-xs text-warning fw-medium mt-xs">
          <Icon name="memory" className="icon-before" />
          ~{vramEstimate.vramDisplay} VRAM
        </div>
      )
    }
    return null
  }, [isCreateMode, vramEstimate.loading, vramEstimate.vramDisplay])

  // A queued import (config with remote assets) answers with a job id;
  // the config file exists only once the job finishes, so creation must
  // not navigate to the editor before that — and a download failure has
  // to surface here instead of after a premature success toast. A
  // response without a job id is a synchronous import: config written.
  const waitForImportJob = async (result) => {
    const jobId = result?.uuid || result?.ID
    if (!jobId) return false
    addToast('Import queued — downloading model assets…', 'info')
    await waitForJob(jobId, {
      getStatus: modelsApi.getJobStatus,
      signal: importAbortRef.current.signal,
    })
    return true
  }

  // Interactive save — uses PATCH (edit mode) or importConfig (create mode)
  const handleInteractiveSave = async () => {
    setSaving(true)
    try {
      const patchFlat = {}
      for (const path of activeFieldPaths) {
        if (!(path in values)) continue
        // The LLM template starts context_size at 0, a placeholder. Saved as a
        // value it would pin the window instead of letting the server size it.
        if (path === 'context_size' && isCreateMode && isUnsetContextSize(values[path])) continue
        patchFlat[path] = values[path]
      }
      if (!isCreateMode) {
        for (const path of removedPaths) patchFlat[path] = null
      }
      if (patchFlat['router.classifier'] === 'decisions') {
        const available = await modelsApi.listNativeCapabilities()
        if (!available?.data?.some(m => m.id === patchFlat['router.classifier_model'] && m.capabilities?.includes('decisions'))) {
          throw new Error('Select an eligible native Decisions classifier model')
        }
      }
      const config = unflattenConfig(patchFlat)

      if (isCreateMode) {
        const modelName = values['name']
        if (!modelName?.trim()) { addToast('Model name is required', 'error'); setSaving(false); return }
        if (!/^[a-zA-Z0-9_.-]+$/.test(modelName.trim())) { addToast('Invalid model name — use only letters, numbers, hyphens, underscores, and dots', 'error'); setSaving(false); return }
        const result = await modelsApi.importConfig(JSON.stringify(config), 'application/json')
        await waitForImportJob(result)
        addToast('Model created successfully', 'success')
        // replace: the transient create URL shouldn't sit in history, so
        // Back (browser or in-page) skips it and returns to the linking page.
        navigate(`/app/model-editor/${encodeURIComponent(modelName.trim())}`, { replace: true, state: backState })
      } else {
        await modelsApi.patchConfig(name, config)
        watchLoadedModel(name)
        const kept = Object.fromEntries(Object.entries(values).filter(([path]) => activeFieldPaths.has(path)))
        setSelectedPaths(activeFieldPaths)
        setValues(kept)
        setInitialValues(structuredClone(kept))
        try {
          const data = await modelsApi.getEditConfig(name)
          const refreshedYaml = data?.config || ''
          setServerConfig(data)
          setYamlText(refreshedYaml)
          setSavedYamlText(refreshedYaml)
        } catch { /* ignore refresh failure */ }
        setTabSwitchWarning(false)
        addToast('Configuration saved', 'success')
      }
    } catch (err) {
      if (err?.name === 'AbortError') return
      addToast(`Save failed: ${err.message}`, 'error')
    } finally {
      setSaving(false)
    }
  }

  // Replaces the config file with text and shows it in both tabs.
  const saveYaml = async (text) => {
    const response = await fetch(apiUrl(`/models/edit/${encodeURIComponent(name)}`), {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-yaml' },
      body: text,
    })
    const data = await response.json()
    if (!response.ok || data.success === false) {
      throw new Error(data.error || `HTTP ${response.status}`)
    }
    // Refresh interactive state from saved YAML
    setSavedYamlText(text)
    let parsedName = null
    try {
      const parsed = YAML.parse(text)
      parsedName = parsed?.name ?? null
      const flat = flattenConfig(parsed || {}, leafPaths)
      setValues(flat)
      setInitialValues(structuredClone(flat))
      setSelectedPaths(new Set(Object.keys(flat)))
    } catch { /* ignore parse failure */ }
    watchLoadedModel(parsedName || name)
    setTabSwitchWarning(false)
    // When the model was renamed via the YAML `name:` field, the current
    // editor URL points at a name that no longer exists on the backend.
    // Redirect so refreshes and subsequent saves hit the new name.
    if (parsedName && parsedName !== name) {
      navigate(`/app/model-editor/${encodeURIComponent(parsedName)}`, { replace: true, state: backState })
      return
    }
    try {
      setServerConfig(await modelsApi.getEditConfig(name))
    } catch { /* opening the restore reads it again */ }
  }

  // Reads the config again first: another page may have pinned, disabled or
  // edited the model since this one loaded it, and a restore keeps the state.
  const openRestore = async () => {
    setCheckingRestore(true)
    try {
      const data = await modelsApi.getEditConfig(name)
      setServerConfig(data)
      const changes = restoreState(data)?.changes
      if (changes) setPendingRestore({ original: data.original_config, changes })
    } catch (err) {
      addToast(t('restore.failed', { error: err.message }), 'error')
    } finally {
      setCheckingRestore(false)
    }
  }

  const confirmRestore = async () => {
    setSaving(true)
    try {
      await saveYaml(pendingRestore.original)
      setYamlText(pendingRestore.original)
      setFormVersion(v => v + 1)
      addToast(t('restore.done'), 'success')
    } catch (err) {
      addToast(t('restore.failed', { error: err.message }), 'error')
    } finally {
      setSaving(false)
      setPendingRestore(null)
    }
  }

  // YAML save — sends raw text
  const handleYamlSave = async () => {
    setSaving(true)
    try {
      if (isCreateMode) {
        // In create mode, import the YAML as a new config
        const result = await modelsApi.importConfig(yamlText, 'application/x-yaml')
        await waitForImportJob(result)
        addToast('Model created successfully', 'success')
        try {
          const parsed = YAML.parse(yamlText)
          if (parsed?.name) navigate(`/app/model-editor/${encodeURIComponent(parsed.name)}`, { replace: true, state: backState })
          else navigate(backState ? backState.from : '/app/models?view=installed')
        } catch { navigate(backState ? backState.from : '/app/models?view=installed') }
      } else {
        await saveYaml(yamlText)
        addToast('Config saved', 'success')
      }
    } catch (err) {
      if (err?.name === 'AbortError') return
      addToast(`Save failed: ${err.message}`, 'error')
    } finally {
      setSaving(false)
    }
  }

  const createYamlPreview = useMemo(() => {
    if (!isCreateMode || tab !== 'yaml') return ''
    const patchFlat = {}
    for (const path of activeFieldPaths) {
      if (!(path in values) || values[path] === '' || values[path] === null) continue
      if (path === 'context_size' && isUnsetContextSize(values[path])) continue
      patchFlat[path] = values[path]
    }
    try {
      return YAML.stringify(unflattenConfig(patchFlat))
    } catch { return '' }
  }, [isCreateMode, tab, values, activeFieldPaths])

  const handleAddField = (field) => {
    setSelectedPaths(prev => new Set(prev).add(field.path))
    if (!(field.path in values)) {
      setValues(prev => ({ ...prev, [field.path]: field.default ?? defaultForType(field.ui_type) }))
    }
    setCollapsedSections(prev => {
      const next = new Set(prev)
      next.delete(field.section)
      return next
    })
    setTimeout(() => {
      sectionRefs.current[field.section]?.scrollIntoView({ behavior: scrollBehavior(), block: 'start' })
    }, 50)
  }

  // A change to a field that may not be in the form yet, like known_usecases
  // from the cloud-proxy vision switch.
  const handleAddedFieldChange = (path, val) => {
    setSelectedPaths(prev => (prev.has(path) ? prev : new Set(prev).add(path)))
    handleFieldChange(path, val)
  }

  const handleRemoveField = (path) => {
    setSelectedPaths(prev => {
      const next = new Set(prev)
      next.delete(path)
      return next
    })
  }

  const handleFieldChange = (path, val) => {
    setValues(prev => {
      const next = { ...prev, [path]: val }
      // A classifier change invalidates its dependent model, not a tuned threshold.
      if (prev[path] !== val) {
        for (const field of fields) {
          if (field.autocomplete_by?.field === path) next[field.path] = ''
        }
      }
      return next
    })
  }

  // Runtime tuning sets a key or, with undefined, unsets it.
  const handleRuntimeChange = (path, val) => {
    if (val === undefined) {
      setSelectedPaths(prev => { const next = new Set(prev); next.delete(path); return next })
      setValues(prev => { const next = { ...prev }; delete next[path]; return next })
      return
    }
    setSelectedPaths(prev => new Set(prev).add(path))
    handleFieldChange(path, val)
  }

  const discardTemplate = () => {
    setConfirmDiscard(false)
    setSelectedTemplate(null)
    setValues({})
    setSelectedPaths(new Set())
  }

  const toggleSection = (id) => {
    setCollapsedSections(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const loading = metaLoading || configLoading
  const showTemplateSelector = isCreateMode && !selectedTemplate

  if (loading) return <div className="page page--medium loading-center"><PageLoading /></div>
  if (metaError) {
    return (
      <div className="page page--medium">
        <EmptyState variant="unavailable" body={`Failed to load config metadata: ${metaError}`} />
      </div>
    )
  }

  const backPage = isCreateMode && selectedTemplate ? t('actions.templates')
    : backState ? backState.fromLabel
    : t('actions.models')

  return (
    <FormContextProvider formData={values}>
    <div className="page page--medium p-0">
      {/* Header */}
      <div className="me-head">
        <div>
          <h1 className="page-title">{isCreateMode ? t('title.add') : t('title.edit')}</h1>
          <p className="page-subtitle">
            {isCreateMode
              ? (showTemplateSelector ? t('subtitle.chooseModelType') : `${t('subtitle.newModel')}${selectedTemplate ? ` — ${selectedTemplate.label}` : ''}`)
              : name}
          </p>
          {restore?.reason && (
            <p className="text-note" id="restore-reason" data-testid="restore-reason">
              {t(`restore.reasons.${restore.reason}`)}
            </p>
          )}
        </div>
        <div className="hstack">
          <Button icon="arrow-left" onClick={() => {
            if (isCreateMode && selectedTemplate) { if (createDirty) setConfirmDiscard(true); else discardTemplate() }
            else if (backState) navigate(backState.from)
            else navigate(isCreateMode ? '/app/models' : '/app/models?view=installed')
          }}>
            {t('actions.backTo', {page: backPage})}
          </Button>
          {/* Adding a model from a file or a Hugging Face repository is the
              import flow; it starts here as well as from the models list. */}
          {showTemplateSelector && (
            <Button icon="upload" data-testid="add-model-import" onClick={() => navigate('/app/import-model')}>
              {tModels('actions.importModel')}
            </Button>
          )}
          {!isCreateMode && restore && (
            <Button
              icon="history" busy={checkingRestore} disabled={saving || checkingRestore || Boolean(restore.reason)}
              aria-describedby={restore.reason ? 'restore-reason' : undefined}
              onClick={openRestore} data-testid="editor-restore"
            >
              {t('restore.button')}
            </Button>
          )}
          {!showTemplateSelector && tab === 'interactive' && (
            <Button variant={isDirty ? 'primary' : 'secondary'} icon="save" busy={saving} onClick={handleInteractiveSave} disabled={saving || !isDirty || blockedByRuntime || invalidFields.length > 0} data-testid="editor-save">
              {saving ? t('actions.saving') : (isCreateMode ? t('actions.createModel') : (isDirty ? t('actions.saveChanges') : t('actions.saved')))}
            </Button>
          )}
          {!showTemplateSelector && tab === 'yaml' && (
            <Button variant={isDirty ? 'primary' : 'secondary'} icon="save" busy={saving} onClick={handleYamlSave} disabled={saving || !isDirty} data-testid="editor-save">
              {saving ? t('actions.saving') : (isCreateMode ? t('actions.createModel') : (isDirty ? t('actions.saveChanges') : t('actions.saved')))}
            </Button>
          )}
        </div>
      </div>

      <UnsavedChangesGuard when={!saving && (isCreateMode ? createDirty : isDirty)} />
      <ConfirmDialog
        open={confirmDiscard}
        title={tCommon('unsaved.title')}
        message={tCommon('unsaved.message')}
        confirmLabel={tCommon('unsaved.leave')}
        danger
        onConfirm={discardTemplate}
        onCancel={() => setConfirmDiscard(false)}
      />

      {running && isDirty && (
        <Callout tone="warn" role="status" className="mb-md" testId="editor-stops-model">
          {t('notices.stopsModel', { name })}
        </Callout>
      )}
      {invalidFields.length > 0 && (
        <Callout tone="error" role="status" className="mb-md" testId="editor-invalid">
          {t('notices.invalidFields', { fields: invalidFields.map(p => fieldsByPath[p]?.label || p).join(', ') })}
        </Callout>
      )}

      <ConfirmDialog
        open={Boolean(pendingRestore)}
        title={t('restore.title')}
        message={pendingRestore && (
          <div className="stack stack--sm">
            {isDirty && <Callout tone="warn">{t('restore.unsaved')}</Callout>}
            <p>{t('restore.message')}</p>
            <ul className="me-restore">
              {pendingRestore.changes.map(change => (
                <li key={change.path}>
                  <code className="fw-semibold">{change.path}</code>
                  <dl className="me-restore__values">
                    <dt>{t('restore.current')}</dt>
                    <dd><ConfigValue change={change} side="current" absent={t('restore.absent')} /></dd>
                    <dt>{t('restore.original')}</dt>
                    <dd><ConfigValue change={change} side="original" absent={t('restore.absent')} /></dd>
                  </dl>
                </li>
              ))}
            </ul>
          </div>
        )}
        confirmLabel={t('restore.confirm')}
        pendingLabel={t('restore.restoring')}
        pending={saving}
        onConfirm={confirmRestore}
        onCancel={() => setPendingRestore(null)}
      />

      {/* Live failover health; renders only when this model is a chain */}
      {!isCreateMode && <ModelFailoverStatus name={name} addToast={addToast} />}

      {/* Template selector (create mode, step 1) */}
      {showTemplateSelector && <TemplateSelector onSelect={handleSelectTemplate} />}

      {/* Tabs (hidden during template selection) */}
      {!showTemplateSelector && (
        <div>
          <div className="me-tabs">
            {['interactive', 'yaml'].map(tb => {
              const active = tab === tb
              const blocked = !active && isDirty
              return (
                <button
                  key={tb}
                  onClick={() => {
                    if (active) return
                    if (blocked) { setTabSwitchWarning(true); return }
                    setTabSwitchWarning(false)
                    setTab(tb)
                  }}
                  className={`me-tab${active ? ' me-tab--on' : ''}${blocked ? ' me-tab--blocked' : ''}`}
                >
                  <Icon name={tb === 'interactive' ? 'sliders' : 'code'} className="icon-before" />
                  {tb === 'interactive' ? t('tabs.interactive') : t('tabs.yaml')}
                </button>
              )
            })}
          </div>
          {tabSwitchWarning && isDirty && (
            <div className="me-warn">
              <Icon name="warning" />
              <span>{t('actions.switchWarning')}</span>
              <Button className="ml-auto" onClick={() => {
                  if (tab === 'yaml') {
                    setYamlText(savedYamlText)
                  } else {
                    setValues(structuredClone(initialValues))
                    setSelectedPaths(new Set(Object.keys(initialValues)))
                  }
                  setTabSwitchWarning(false)
                  setTab(tab === 'yaml' ? 'interactive' : 'yaml')
                }}>
                {t('actions.discardAndSwitch')}
              </Button>
            </div>
          )}
        </div>
      )}

      {/* YAML Tab */}
      {!showTemplateSelector && tab === 'yaml' && (
        <div className="me-pad--bottom">
          {isCreateMode && (
            <p className="text-sub mb-sm">
              {t('tabs.yamlDescription')}
            </p>
          )}
          <CodeEditor
            value={isCreateMode ? (yamlText || createYamlPreview) : yamlText}
            onChange={setYamlText}
            minHeight="calc(100vh - 260px)"
            fields={fields}
          />
        </div>
      )}

      {/* Interactive Tab */}
      {!showTemplateSelector && tab === 'interactive' && (
        <Fragment key={formVersion}>
          {/* Model name input (create mode) */}
          {isCreateMode && (
            <div className="me-pad mb-md">
              <div className="card pad-md">
                <label className="form-label fw-semibold">
                  <Icon name="tag" className="icon-before text-primary" />
                  {t('forms.modelName.label')}
                </label>
                <input
                  className="input max-w-400"
                  type="text"
                  value={values['name'] || ''}
                  onChange={e => handleFieldChange('name', e.target.value)}
                  placeholder={t('forms.modelName.placeholder')}
                />
                <p className="text-meta mt-xs">
                  {t('forms.modelName.hint')}
                </p>
              </div>
            </div>
          )}

          {/* Field browser */}
          <div className="me-pad">
            <FieldBrowser
              fields={formFields}
              activeFieldPaths={activeFieldPaths}
              onAddField={handleAddField}
            />
          </div>

          {/* Two-column layout. Both columns flow at body-scroll height —
              no inner overflow:auto here, so the global footer ends up
              below the content (like every other page) instead of pinned
              to the viewport bottom, eating editing space on short screens. */}
          <div className="set-layout">
            {/* Sidebar — sticks to the top of the viewport as the body scrolls. */}
            <nav className="set-rail">
              {showRuntime && (
                <button
                  onClick={() => scrollTo('runtime')}
                  className={`set-rail__item${activeSection === 'runtime' ? ' set-rail__item--on' : ''}`}
                  data-testid="rail-runtime"
                >
                  <Icon name="gauge" className="set-rail__icon" />
                  {t('engineSettings.title')}
                </button>
              )}
              {activeSections.map(s => (
                <button
                  key={s.id}
                  onClick={() => scrollTo(s.id)}
                  className={`set-rail__item${activeSection === s.id ? ' set-rail__item--on' : ''}`}
                >
                  <Icon name={SECTION_ICONS[s.id] || 'settings'} className="set-rail__icon" />
                  {s.label}
                  <span className="ml-auto text-meta">
                    {fieldsBySection[s.id]?.length || 0}
                  </span>
                </button>
              ))}
              {!showRuntime && activeSections.length === 0 && (
                <div className="text-note pad-sm">
                  {t('forms.empty.nav')}
                </div>
              )}
            </nav>

            {/* Content */}
            <div
              className="me-body"
            >
              {showRuntime && (
                <div ref={el => { sectionRefs.current.runtime = el }} className="mb-xl">
                  <div className="card pad-md" data-testid="editor-runtime">
                    <EngineRuntimeSection
                      engine={runtimeEngine}
                      state={runtimeState}
                      contextAnnotation={vramAnnotation}
                      model={name}
                      values={values}
                      onChange={handleRuntimeChange}
                      readOnly={!isAdmin}
                      onValidity={setRuntimeValid}
                      onOpenYaml={() => {
                        if (isDirty) { setTabSwitchWarning(true); return }
                        setTab('yaml')
                      }}
                    />
                  </div>
                </div>
              )}

              {!showRuntime && activeSections.length === 0 && (
                // .loading-center is a flex row, which set the icon, the title and
                // the text side by side with no gap; this is a stacked empty state.
                <EmptyState
                  variant="first-run"
                  icon="sliders"
                  title={t('forms.empty.title')}
                  level={3}
                  body={t('forms.empty.text')}
                  testId="editor-no-fields"
                />
              )}

              {activeSections.map(s => {
                const sectionFields = fieldsBySection[s.id] || []
                const isCollapsed = collapsedSections.has(s.id)
                return (
                  <div key={s.id} ref={el => sectionRefs.current[s.id] = el} className="mb-xl">
                    <h3
                      onClick={() => toggleSection(s.id)}
                      className={`me-section-head${isCollapsed ? ' me-section-head--collapsed' : ''}`}
                    >
                      <Icon name={isCollapsed ? 'chevron-right' : 'chevron-down'} className="me-chevron" />
                      <Icon name={SECTION_ICONS[s.id] || 'settings'} className="me-section-icon" />
                      {s.label}
                      <span className="text-xs fw-normal text-muted">
                        ({sectionFields.length})
                      </span>
                    </h3>
                    {/* A folded section stays mounted while it holds text that
                        does not parse: unmounting would drop what was typed. */}
                    {(!isCollapsed || sectionFields.some(f => invalidPaths.has(f.path))) && (
                      <div hidden={isCollapsed}>
                      <div className="card">
                        {sectionFields.map(field => (
                          <ConfigFieldRenderer
                            key={field.path}
                            field={field}
                            value={values[field.path]}
                            onChange={val => handleFieldChange(field.path, val)}
                            onRemove={field.path === 'name' ? undefined : handleRemoveField}
                            onInvalid={reportInvalid}
                            annotation={field.path === 'context_size' ? vramAnnotation : undefined}
                          />
                        ))}
                        {s.id === 'proxy' && values.backend === 'cloud-proxy' && (!activeFieldPaths.has('proxy.mode') || values['proxy.mode'] !== 'translate') && (
                          <ProxyVisionSwitch usecases={values.known_usecases} onChange={v => handleAddedFieldChange('known_usecases', v)} />
                        )}
                      </div>
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          </div>
        </Fragment>
      )}
    </div>
    </FormContextProvider>
  )
}
