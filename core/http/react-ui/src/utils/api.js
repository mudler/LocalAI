import { isPartialRead } from './partialRead'
import { API_CONFIG } from './config'
import { localDailyPath, localHistoryPath, nodeDailyPath, nodeHistoryPath, nodesDailyPath, NODES_HISTORY_PATH } from './nodeTelemetry'
import { apiUrl } from './basePath'
import { chatsListPath } from './chatsQuery'
import { addonsApi } from './addonsClient'
import { confirmedPost } from './upgradeRun'
import { createSharesApi } from './sharesApi'
import { createFolderSharesApi } from './folderSharesApi'
import { createPageSharesApi } from './pageSharesApi'
import { reportUnauthorized } from './sessionEvents'
import { INCOGNITO_HEADER, forgetIncognitoChat, incognitoChatLevel, incognitoHeaders } from './incognito'
import { languageHeaders } from './requestLanguage'

const enc = encodeURIComponent
// The mark of words a person typed (TypedHeader of the chat routes).
const TYPED = { 'X-LocalAI-Typed': 'true' }
const userQ = (userId) => userId ? `?user_id=${enc(userId)}` : ''

async function handleResponse(response) {
  if (!response.ok) {
    // One place hears every expired session. The session provider decides
    // whether this 401 ends it; the call still fails as before.
    if (response.status === 401) reportUnauthorized(response.url)
    let errorMessage = `HTTP ${response.status}`
    let errorBody = null
    try {
      const data = await response.json()
      errorBody = data
      if (data?.error?.message) errorMessage = data.error.message
      else if (data?.error) errorMessage = data.error
    } catch (_e) {
      // response wasn't JSON
    }
    const err = new Error(errorMessage)
    // Preserve the parsed body + status so handlers can pattern-match on
    // structured responses (e.g. the import form's ambiguity picker).
    err.status = response.status
    err.body = errorBody
    throw err
  }
  const contentType = response.headers.get('content-type')
  if (contentType && contentType.includes('application/json')) {
    return response.json()
  }
  return response
}

// A POST whose answer is read as a stream (the AI calls of a page). The same
// headers and the same 401 handling as fetchJSON; the Response is returned as
// it is, so the caller reads the body and decides on a refusal.
async function postStream(endpoint, body, { headers, signal } = {}) {
  const init = {
    method: 'POST',
    headers: languageHeaders(incognitoHeaders({ 'Content-Type': 'application/json', Accept: 'text/event-stream', ...headers })),
    body: JSON.stringify(body),
    signal,
  }
  const response = await fetch(apiUrl(endpoint), init)
  if (response.status === 401) reportUnauthorized(response.url)
  return response
}

function buildUrl(endpoint, params) {
  const url = new URL(apiUrl(endpoint), window.location.origin)
  if (params) {
    Object.entries(params).forEach(([key, value]) => {
      if (value !== undefined && value !== null && value !== '') {
        url.searchParams.set(key, value)
      }
    })
  }
  return url.toString()
}

async function fetchJSON(endpoint, options = {}) {
  const init = {
    headers: { 'Content-Type': 'application/json', ...options.headers },
    ...options,
  }
  // While an incognito chat is open, every request carries its level.
  init.headers = languageHeaders(incognitoHeaders(init.headers))
  const response = await fetch(apiUrl(endpoint), init)
  return handleResponse(response)
}

async function postJSON(endpoint, body, options = {}) {
  return fetchJSON(endpoint, {
    method: 'POST',
    body: JSON.stringify(body),
    ...options,
  })
}

// Engine runtime settings: the engines whose settings LocalAI maps, the
// settings the model editor's Runtime tuning section draws, and the two-way
// translation between a model config and an engine command line.
//
//   list({ backend })                -> { engines: [{ id, name, binary, backends, capabilities }] }
//                                       backend: only the engine that serves it
//   settingsSchema(engine)           -> { id, name, binary, capabilities, flags, groups, combined, presets,
//                                         reserved_options, placement, example }
//   commandPreview(engine, config)   -> { command, warnings }          config: a model config (YAML keys)
//   parseCommand(engine, command)    -> { fields, options, unmapped: [{ flag, value, reason }], warnings, placements }
//   placement(engine, body)          -> { option, placement, raw }     body: { placement } builds an entry,
//                                                                     { option } reads one back
export const engineSettingsApi = {
  // An empty backend is a real question (a model with no backend), so the
  // parameter is kept even when empty.
  list: (params, options) => fetchJSON(params?.backend === undefined
    ? API_CONFIG.endpoints.engines
    : `${API_CONFIG.endpoints.engines}?backend=${encodeURIComponent(params.backend)}`, options),
  settingsSchema: (engine, options) => fetchJSON(API_CONFIG.endpoints.engineSettingsSchema(engine), options),
  commandPreview: (engine, config, options) => postJSON(API_CONFIG.endpoints.engineCommandPreview(engine), { config }, options),
  parseCommand: (engine, command, options) => postJSON(API_CONFIG.endpoints.engineParseCommand(engine), { command }, options),
  placement: (engine, body, options) => postJSON(API_CONFIG.endpoints.enginePlacement(engine), body, options),
}

// Models API
export const modelsApi = {
  // Dry-run the install of a gallery entry (admin only). Nothing is installed.
  // body: { entry, base_config?, probe? }; the answer is a SimulateReport.
  simulate: (body, options) => postJSON('/models/simulate', body, options),
  list: (params) => fetchJSON(buildUrl(API_CONFIG.endpoints.models, params)),
  // Remote sources (Hugging Face and the sources that add-ons provide). params
  // come from remoteSearchParams().
  search: (params, options) => fetchJSON(buildUrl(API_CONFIG.endpoints.modelsSearch, params), options),
  // The installed sources with their filters, the person's enabled set, and
  // the enabled IDs that no installed add-on provides.
  searchSources: (options) => fetchJSON(API_CONFIG.endpoints.modelsSearchSources, options),
  setSearchSources: (enabled) => fetchJSON(API_CONFIG.endpoints.modelsSearchSources, { method: 'PUT', body: JSON.stringify({ enabled }) }),
  // What one search result offers: files grouped by quantization, licence,
  // gated flag, description, the backend an import would pick.
  remoteFiles: (uri, options) => fetchJSON(buildUrl(API_CONFIG.endpoints.modelsRemoteFiles, { uri }), options),
  // The gallery estimate for a remote repository: one variant, and every
  // variant in `variants`. file is the first file of a variant; omitted means
  // the recommended one.
  remoteEstimate: (uri, file, contexts, options) => fetchJSON(
    buildUrl(API_CONFIG.endpoints.modelsRemoteEstimate, {
      uri,
      ...(file ? { file } : {}),
      ...(contexts?.length ? { contexts: contexts.join(',') } : {}),
    }),
    options,
  ),
  listV1: () => fetchJSON(API_CONFIG.endpoints.modelsList),
  // The live cold load of a model in distributed mode: phase, node, progress
  // and the phase budget. 404 when no load runs.
  loadStatus: (id) => fetchJSON(API_CONFIG.endpoints.modelLoadStatus(id)),
  listNativeCapabilities: () => fetchJSON('/v1/models/capabilities'),
  listCapabilities: () => fetchJSON(API_CONFIG.endpoints.modelsCapabilities),
  listAliases: () => fetchJSON(API_CONFIG.endpoints.modelsAliases),
  // variant is optional. Omitting it lets the server auto-select the best
  // build for this host, which is what the listing's auto_variant predicted.
  // contextSize is optional too: the window to write into the installed config,
  // as the recommendation reports it.
  install: (id, variant, contextSize) => postJSON(
    buildUrl(API_CONFIG.endpoints.installModel(id), {
      ...(variant ? { variant } : {}),
      ...(contextSize > 0 ? { context_size: contextSize } : {}),
    }),
    {}
  ),
  // The curated first-run choice for this machine. Open to every signed-in user.
  recommended: () => fetchJSON(API_CONFIG.endpoints.modelsRecommended),
  delete: (id) => postJSON(API_CONFIG.endpoints.deleteModel(id), {}),
  estimate: (id, contexts) => fetchJSON(
    buildUrl(API_CONFIG.endpoints.modelEstimate(id),
      contexts?.length ? { contexts: contexts.join(',') } : {})
  ),
  // Companion to estimate: the listing reports only has_variants, so the
  // description is fetched per entry, on demand.
  variants: (id) => fetchJSON(API_CONFIG.endpoints.modelVariants(id)),
  getConfigJson: (name) => fetchJSON(API_CONFIG.endpoints.modelConfigJson(name)),
  getJob: (uid) => fetchJSON(API_CONFIG.endpoints.modelJob(uid)),
  apply: (body) => postJSON(API_CONFIG.endpoints.modelsApply, body),
  deleteByName: (name) => postJSON(API_CONFIG.endpoints.modelsDelete(name), {}),
  reload: () => postJSON(API_CONFIG.endpoints.modelsReload, {}),
  importUri: (body) => postJSON(API_CONFIG.endpoints.modelsImportUri, body),
  importConfig: async (content, contentType = 'application/x-yaml') => {
    const response = await fetch(apiUrl(API_CONFIG.endpoints.modelsImport), {
      method: 'POST',
      headers: { 'Content-Type': contentType },
      body: content,
    })
    return handleResponse(response)
  },
  getJobStatus: (uid) => fetchJSON(API_CONFIG.endpoints.modelsJobStatus(uid)),
  getStorage: () => fetchJSON(API_CONFIG.endpoints.modelsStorage),
  getEditConfig: (name) => fetchJSON(API_CONFIG.endpoints.modelEditGet(name)),
  editConfig: (name, body) => postJSON(API_CONFIG.endpoints.modelEdit(name), body),
  toggleState: (name, action) => fetchJSON(API_CONFIG.endpoints.modelToggleState(name, action), { method: 'PUT' }),
  togglePinned: (name, action) => fetchJSON(API_CONFIG.endpoints.modelTogglePinned(name, action), { method: 'PUT' }),
  getConfigMetadata: (section) => fetchJSON(
    section ? `${API_CONFIG.endpoints.configMetadata}?section=${section}`
            : API_CONFIG.endpoints.configMetadata
  ),
  getAutocomplete: (provider) => fetchJSON(API_CONFIG.endpoints.configAutocomplete(provider)),
  estimateVram: (body, options) => postJSON(API_CONFIG.endpoints.vramEstimate, body, options),
  patchConfig: (name, patch) => fetchJSON(API_CONFIG.endpoints.configPatch(name), {
    method: 'PATCH',
    body: JSON.stringify(patch),
  }),
  backendUsecases: () => fetchJSON('/api/backends/usecases'),
  // The model read model of the Changes page. checkUpdatesNow reads the
  // galleries again and waits for the check (at most 60 s).
  updates: () => fetchJSON(API_CONFIG.endpoints.modelUpdates),
  checkUpdatesNow: () => postJSON(API_CONFIG.endpoints.modelUpdatesCheck, {}),
  // body: { config_only, choices: { key: 'mine' | 'gallery' } }. A 409 with
  // `keys` in err.body names the edited keys that still need a choice.
  upgrade: (name, body = {}) => postJSON(API_CONFIG.endpoints.modelUpgrade(name), body),
  retryUpgrade: (name) => postJSON(API_CONFIG.endpoints.modelUpgradeRetry(name), {}),
  removeOld: (name) => postJSON(API_CONFIG.endpoints.modelRemoveOld(name), {}),
  // body: {} or { gallery, entry }. A 409 with `candidates` ("gallery@entry")
  // in err.body means more than one gallery lists the model. It runs no check.
  adopt: (name, body = {}) => postJSON(API_CONFIG.endpoints.modelAdopt(name), body),
  // Leave models untracked (dismissed true) or track them again. The list is
  // kept on the server. Answers { dismissed, changed, skipped }.
  dismiss: (names, dismissed = true) => postJSON(API_CONFIG.endpoints.modelUpdatesDismiss, { names, dismissed: Boolean(dismissed) }),
  // The configured galleries: [{ name, url }].
  galleries: () => fetchJSON(API_CONFIG.endpoints.modelsGalleries),
  setHold: (name, hold) => fetchJSON(API_CONFIG.endpoints.modelHold(name), { method: 'PUT', body: JSON.stringify({ hold: Boolean(hold) }) }),
}

// Remotes API (admin). A remote is another LocalAI, an
// OpenAI-compatible service or Anthropic; each model it lists becomes an
// ordinary model entry here. The key is write-only: no call returns it.
export const remotesApi = {
  // Checks the address and the key and lists the models. A failed check is an
  // answer, not an error: { ok: false, step } with a 200.
  test: (body) => postJSON(API_CONFIG.endpoints.remotesTest, body),
  create: (body) => postJSON(API_CONFIG.endpoints.remotes, body),
  list: () => fetchJSON(API_CONFIG.endpoints.remotes),
  update: (id, body) => fetchJSON(API_CONFIG.endpoints.remote(id), { method: 'PATCH', body: JSON.stringify(body) }),
  // entries: 'remove' deletes the models of the remote, 'keep' detaches them.
  remove: (id, entries) => fetchJSON(buildUrl(API_CONFIG.endpoints.remote(id), { entries }), { method: 'DELETE' }),
  refresh: (id) => postJSON(API_CONFIG.endpoints.remoteRefresh(id), {}),
  adopt: (id, models) => postJSON(API_CONFIG.endpoints.remoteAdopt(id), { models }),
}

// Backends API
export const backendsApi = {
  list: (params) => fetchJSON(buildUrl(API_CONFIG.endpoints.backends, params)),
  listInstalled: () => fetchJSON(API_CONFIG.endpoints.backendsInstalled),
  listKnown: () => fetchJSON(API_CONFIG.endpoints.backendsKnown),
  install: (id) => postJSON(API_CONFIG.endpoints.installBackend(id), {}),
  delete: (id) => postJSON(API_CONFIG.endpoints.deleteBackend(id), {}),
  installExternal: (body) => postJSON(API_CONFIG.endpoints.installExternalBackend, body),
  getJob: (uid) => fetchJSON(API_CONFIG.endpoints.backendJob(uid)),
  deleteInstalled: (name) => postJSON(API_CONFIG.endpoints.deleteInstalledBackend(name), {}),
  upgrade: (name) => postJSON(API_CONFIG.endpoints.upgradeBackend(name), {}),
  // The read model of the Changes page. checkUpdates answers from the cache;
  // checkUpdatesNow runs a real check and waits for it (at most 45 s).
  updates: () => fetchJSON(API_CONFIG.endpoints.backendUpdates),
  checkUpdatesNow: () => postJSON(API_CONFIG.endpoints.backendUpdatesCheck, {}),
}

// Update runs. The server orders the items, runs them and keeps the state, so
// a run goes on when the page is closed and a reload finds it again.
export const updateRunsApi = {
  preview: (items) => postJSON(API_CONFIG.endpoints.updateRunsPreview, { items }),
  // A start and a retry carry the confirmation of the administrator's browser.
  start: (items) => fetchJSON(API_CONFIG.endpoints.updateRuns, confirmedPost({ items, source: 'manual' })),
  active: () => fetchJSON(buildUrl(API_CONFIG.endpoints.updateRuns, { active: 1 })),
  // The newest runs, the running one first. A dismissed run is listed only when
  // it is asked for: the history shows it, "Needs you" does not.
  list: (limit = 1, { dismissed = false } = {}) => fetchJSON(buildUrl(API_CONFIG.endpoints.updateRuns, { limit, ...(dismissed ? { dismissed: 1 } : {}) })),
  get: (id) => fetchJSON(API_CONFIG.endpoints.updateRun(id)),
  cancel: (id) => postJSON(API_CONFIG.endpoints.updateRunCancel(id), {}),
  cancelItem: (id, key) => postJSON(API_CONFIG.endpoints.updateRunItemCancel(id, key), {}),
  retry: (id) => fetchJSON(API_CONFIG.endpoints.updateRunRetry(id), confirmedPost({})),
  dismiss: (id) => fetchJSON(API_CONFIG.endpoints.updateRun(id), { method: 'DELETE' }),
}

// Chats API: conversations the server keeps. A message sent while a turn runs
// waits and reaches the model, with any others, at its next request.
export const chatsApi = {
  list: (limit, kind, origin) => fetchJSON(chatsListPath(API_CONFIG.endpoints.chats, limit, kind, origin)),
  // With an agent, its model (when it has one) replaces model. With assistant,
  // the chat gets the LocalAI management tools (admin only, setting on).
  // switches are the drafted switches of a new chat (useChatSwitches): the
  // chat is stored with them.
  // picks are the sandbox profile and the network preset of a new chat,
  // { sandboxProfile, network, hostCommands }, each empty to keep what a new chat has.
  create: (model, title, agentId, assistant, switches, projectId, picks) => postJSON(API_CONFIG.endpoints.chats, {
    ...(model ? { model } : {}), ...(title ? { title } : {}), ...(agentId ? { agent_id: agentId } : {}),
    ...(assistant ? { assistant: true } : {}), ...(switches ? { switches } : {}),
    ...(projectId ? { project_id: projectId } : {}),
    ...(picks?.sandboxProfile ? { sandbox_profile: picks.sandboxProfile } : {}),
    ...(picks?.network ? { network: picks.network } : {}),
    ...(picks?.hostCommands ? { host_commands: true } : {}),
  }),
  get: (id) => fetchJSON(API_CONFIG.endpoints.chat(id)),
  delete: (id) => fetchJSON(API_CONFIG.endpoints.chat(id), { method: 'DELETE' }),
  rename: (id, title) => chatsApi.update(id, { title }),
  // Changes the title, the model or the settings (system prompt, sampling,
  // reasoning effort, context size). A title or a model answers 409 while a
  // turn runs; settings apply from the next turn.
  update: (id, fields) => fetchJSON(API_CONFIG.endpoints.chat(id), { method: 'PATCH', body: JSON.stringify(fields) }),
  // Regenerate and edit start a new turn; both answer 409 while one runs.
  // Resume goes on from where a failed turn stopped; nothing is removed. It
  // answers started: false when the chat is not at a failed turn (a second
  // click, or another window resumed it).
  resume: (id) => postJSON(`${API_CONFIG.endpoints.chat(id)}/resume`, {}),
  regenerate: (id) => postJSON(`${API_CONFIG.endpoints.chat(id)}/regenerate`, {}),
  editMessage: (id, seq, text) => postJSON(`${API_CONFIG.endpoints.chat(id)}/messages/${Number(seq)}/edit`, { text }),
  fork: (id, fromSeq, title) => postJSON(`${API_CONFIG.endpoints.chat(id)}/fork`, {
    ...(fromSeq ? { from_seq: Number(fromSeq) } : {}), ...(title ? { title } : {}),
  }),
  // Search all chats: params are the filters of GET /api/chats/search (agent,
  // origin, role, since, until, group).
  search: (text, limit, params = {}) => fetchJSON(`${API_CONFIG.endpoints.chats}/search${q({ q: text, limit, ...params })}`),
  exportUrl: (id, format) => apiUrl(`${API_CONFIG.endpoints.chat(id)}/export${q({ format })}`),
  // chat is the JSON export (GET .../export?format=json); model replaces its model.
  importChat: (chat, model) => postJSON(`${API_CONFIG.endpoints.chats}/import`, { chat, ...(model ? { model } : {}) }),
  // The raw localStorage value of the old chat page, sent as it is.
  importBrowser: (raw) => fetchJSON(`${API_CONFIG.endpoints.chats}/import/browser`, { method: 'POST', body: raw }),
  // The files of a chat: attached, written by the model or a tool, changed.
  // Paths are the current ones; a files event says the list may have changed.
  files: (id) => fetchJSON(`${API_CONFIG.endpoints.chat(id)}/files`),
  subAgents: (id) => fetchJSON(`${API_CONFIG.endpoints.chat(id)}/agents`),
  subAgentMessages: (id, agentId) => fetchJSON(`${API_CONFIG.endpoints.chat(id)}/agents/${encodeURIComponent(agentId)}/messages`),
  stopSubAgent: (id, agentId) => postJSON(`${API_CONFIG.endpoints.chat(id)}/agents/${encodeURIComponent(agentId)}/stop`, {}),
  answerSubAgent: (id, agentId, request, text) => postJSON(`${API_CONFIG.endpoints.chat(id)}/agents/${encodeURIComponent(agentId)}/answer`, { request, text }),
  // As answerAddonAction: the header keeps tools and keys from approving.
  approveSubAgent: (id, agentId, request, approve) => fetchJSON(`${API_CONFIG.endpoints.chat(id)}/agents/${encodeURIComponent(agentId)}/approve`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': request }, body: JSON.stringify({ request, approve }) }),
  // The server returns at most 1000 entries a call, oldest first, so a long
  // chat is read page by page: the newest messages are on the last page.
  messages: async (id, after = 0) => {
    let all = []
    for (;;) {
      const page = await fetchJSON(`${API_CONFIG.endpoints.chatMessages(id)}?after=${after}&limit=1000`)
      const got = page.messages || []
      all = all.concat(got)
      if (got.length < 1000) return { ...page, messages: all }
      after = got[got.length - 1].seq
    }
  },
  // One line of the transcript, by its seq: the card of a live tool call. The same
  // route and checks as the whole transcript, so it is the chat owner's only.
  card: async (id, seq) => (await fetchJSON(`${API_CONFIG.endpoints.chatMessages(id)}?after=${Number(seq) - 1}&limit=1`)).messages || [],
  // With files the message goes as a form: the server saves the files in the
  // chat's folder of the user's workspace and the model gets their paths.
  // command: { skill } or { agent } of a message typed as a slash command.
  // typed says the person typed text in the composer. The server takes it from
  // nothing else, so no caller but the composer may set it: in a messaging chat
  // such a message gets the MCP and LocalAI tools.
  send: async (id, text, files = [], command, { typed = false } = {}) => {
    const mark = typed ? TYPED : {}
    const cmd = {}
    if (command?.skill) cmd.skill = command.skill
    if (command?.agent) cmd.agent = command.agent.id || command.agent
    if (!files.length) return postJSON(API_CONFIG.endpoints.chatMessages(id), { text, ...cmd }, { headers: { 'Content-Type': 'application/json', ...mark } })
    const form = new FormData()
    form.append('text', text)
    Object.entries(cmd).forEach(([k, v]) => form.append(k, v))
    files.forEach(f => form.append('files', f, f.name))
    const res = await fetch(apiUrl(API_CONFIG.endpoints.chatMessages(id)), { method: 'POST', body: form, headers: languageHeaders(incognitoHeaders(mark)) })
    return handleResponse(res)
  },
  // A waiting message is edited in a text field, so the words are typed.
  // hold: the hold of the editor (holdPending), which the change ends.
  editPending: (id, pid, text, hold) => fetchJSON(API_CONFIG.endpoints.chatPending(id, pid), { method: 'PATCH', body: JSON.stringify({ text, hold: hold || undefined }), headers: { 'Content-Type': 'application/json', ...TYPED } }),
  cancelPending: (id, pid) => fetchJSON(API_CONFIG.endpoints.chatPending(id, pid), { method: 'DELETE' }),
  // Keeps a waiting message from the model while it is edited. Answers
  // { hold, expires_in, message }; the same hold again renews it.
  holdPending: (id, pid, hold) => postJSON(API_CONFIG.endpoints.chatPendingHold(id, pid), { hold: hold || undefined }, { headers: { 'Content-Type': 'application/json', ...TYPED } }),
  releasePending: (id, pid, hold, { keepalive = false } = {}) => fetchJSON(API_CONFIG.endpoints.chatPendingHold(id, pid) + q({ hold }), { method: 'DELETE', keepalive }),
  sendNow: (id) => postJSON(API_CONFIG.endpoints.chatSendNow(id), {}),
  // Takes a chat out of the line of its agent, which has no free place.
  stopWaiting: (id) => postJSON(API_CONFIG.endpoints.chatStopWaiting(id), {}),
  stop: (id) => postJSON(API_CONFIG.endpoints.chatStop(id), {}),
  // The context commands: compact answers the sizes { before, after } in tokens.
  compact: (id) => postJSON(`${API_CONFIG.endpoints.chat(id)}/compact`, {}),
  clear: (id) => postJSON(`${API_CONFIG.endpoints.chat(id)}/clear`, {}),
  // Only a same-origin fetch of this page can set the confirmation header, so
  // no tool or API key answers an add-on for the person.
  answerAddonAction: (id, token) => fetchJSON(`${API_CONFIG.endpoints.chat(id)}/addon-actions`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': id }, body: JSON.stringify({ token }) }),
  // The chat's goal: { goal, replaced }. Stop pauses it.
  goal: (id) => fetchJSON(API_CONFIG.endpoints.chatGoal(id)),
  setGoal: (id, text) => fetchJSON(API_CONFIG.endpoints.chatGoal(id), { method: 'PUT', body: JSON.stringify({ text }) }),
  clearGoal: (id) => fetchJSON(API_CONFIG.endpoints.chatGoal(id), { method: 'DELETE' }),
  resumeGoal: (id) => postJSON(API_CONFIG.endpoints.chatGoalResume(id), {}),
  // The dock: the pages shown beside the chat, kept with the chat.
  dock: (id) => fetchJSON(API_CONFIG.endpoints.chatDock(id)),
  setDock: (id, dock) => fetchJSON(API_CONFIG.endpoints.chatDock(id), { method: 'PUT', body: JSON.stringify(dock) }),
  eventsUrl: (id) => apiUrl(API_CONFIG.endpoints.chatEvents(id)),
}

// The loops of a chat: a prompt the chat sends to itself again, at an interval
// (interval such as "5m") or, with no interval, when the model asks.
export const chatLoopsApi = {
  list: (chat) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/loops`),
  start: (chat, interval, prompt) => postJSON(`/api/chats/${encodeURIComponent(chat)}/loops`, { ...(interval ? { interval } : {}), prompt }),
  setState: (chat, id, state) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/loops/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify({ state }) }),
  stop: (chat, id) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/loops/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  stopAll: (chat) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/loops`, { method: 'DELETE' }),
  // Stops a background job (term, then kill); the job ends as "stopped".
  stopJob: (chat, job) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/jobs/${encodeURIComponent(job)}/kill`, { method: 'POST' }),
}

// MCP Apps of a chat: the page that a tool's MCP server offers, and the tool
// calls of that page. The server holds the MCP connection and checks that the
// chat may use the server on every call.
export const chatAppsApi = {
  resource: (chat, server, uri) => fetchJSON(`/api/chats/${encodeURIComponent(chat)}/mcp-apps/resource?server=${encodeURIComponent(server)}&uri=${encodeURIComponent(uri)}`),
  call: (chat, server, tool, args) => postJSON(`/api/chats/${encodeURIComponent(chat)}/mcp-apps/call`, { server, tool, arguments: args || {} }),
}

// Files API: the user's own workspace. Paths are inside the user's home, "/".
const q = (params) => {
  const sp = new URLSearchParams()
  Object.entries(params).forEach(([k, v]) => { if (v !== undefined && v !== null && v !== '') sp.set(k, String(v)) })
  const s = sp.toString()
  return s ? `?${s}` : ''
}
export const filesApi = {
  list: (path = '/') => fetchJSON(API_CONFIG.endpoints.files + q({ path })),
  // The address that downloads a file, or with inline shows a safe type.
  contentUrl: (path, inline = false) => apiUrl(API_CONFIG.endpoints.filesContent) + q({ path, inline: inline ? 1 : undefined }),
  readText: async (path, limit = 64 * 1024) => (await filesApi.readTextPart(path, limit)).text,
  // readText for an editor: partial says the file is longer than what came.
  readTextPart: async (path, limit) => {
    const res = await fetch(filesApi.contentUrl(path), { headers: { Range: `bytes=0-${limit - 1}` } })
    if (!res.ok) { await handleResponse(res) }
    return { text: await res.text(), partial: isPartialRead(res.status, res.headers.get('Content-Range')) }
  },
  // What the server reads out of a spreadsheet, a CSV or TSV file, a Word
  // document or a presentation: { kind: table | document | slides, ... }.
  preview: (path) => fetchJSON(API_CONFIG.endpoints.filesPreview + q({ path })),
  // Sends the file as the request body. Without base, a file that exists is
  // kept and the new one gets a conflict name (see conflict_of in the answer).
  upload: async (path, file, { base } = {}) => {
    const res = await fetch(apiUrl(API_CONFIG.endpoints.filesContent) + q({ path, base }), {
      method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: file,
    })
    return handleResponse(res)
  },
  // The same upload with progress: fetch cannot report how much of a request
  // body went out, an XMLHttpRequest can. replace overwrites a file that
  // exists; without it the server keeps both. Rejects like handleResponse
  // (an Error with status, body and the error type), or with status 0 when
  // the network failed or signal aborted it.
  uploadWithProgress: (path, file, { replace = false, onProgress, signal } = {}) => new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', apiUrl(API_CONFIG.endpoints.filesContent) + q({ path, overwrite: replace ? 1 : undefined }))
    xhr.setRequestHeader('Content-Type', 'application/octet-stream')
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress?.(e.loaded) }
    const fail = (status, body, message) => {
      const err = new Error(message || `HTTP ${status}`)
      err.status = status
      err.body = body
      err.type = body?.error?.type
      reject(err)
    }
    xhr.onload = () => {
      let body = null
      try { body = JSON.parse(xhr.responseText) } catch { body = null }
      if (xhr.status >= 200 && xhr.status < 300) resolve(body)
      else fail(xhr.status, body, body?.error?.message || (typeof body?.error === 'string' ? body.error : ''))
    }
    xhr.onerror = () => fail(0, null, 'network')
    xhr.onabort = () => fail(0, null, 'aborted')
    if (signal) {
      if (signal.aborted) { xhr.abort(); return }
      signal.addEventListener('abort', () => xhr.abort(), { once: true })
    }
    xhr.send(file)
  }),
  mkdir: (path) => postJSON(API_CONFIG.endpoints.filesFolders, { path }),
  move: (from, to) => postJSON(API_CONFIG.endpoints.filesMove, { from, to }),
  remove: (path) => fetchJSON(API_CONFIG.endpoints.files + q({ path }), { method: 'DELETE' }),
  trashCount: () => fetchJSON(`${API_CONFIG.endpoints.filesTrash}/count`),
  trashEntries: (before) => fetchJSON(`${API_CONFIG.endpoints.filesTrash}/entries` + q({ before, limit: 50 })),
  trashPreview: (rev) => fetchJSON(`${API_CONFIG.endpoints.filesTrash}/preview` + q({ rev })),
  // Deletes for good: everything in the Trash, or the one entry of a revision.
  // Neither can be undone. Both answer { files, folders, bytes }.
  emptyTrash: () => fetchJSON(API_CONFIG.endpoints.filesTrash, { method: 'DELETE' }),
  purgeTrash: (rev) => fetchJSON(`${API_CONFIG.endpoints.filesTrash}/${enc(rev)}`, { method: 'DELETE' }),
  // Extracts an archive of the files into dest, or into a new folder next to it.
  // Answers { dest, rev, files, folders, bytes, skipped, skipped_count, conflicts }.
  extract: (path, dest) => postJSON(API_CONFIG.endpoints.filesExtract, dest ? { path, dest } : { path }),
  undo: (rev, skipConflicts = false) => postJSON(API_CONFIG.endpoints.filesUndo, { rev, skip_conflicts: skipConflicts }),
  history: (path = '/', limit) => fetchJSON(API_CONFIG.endpoints.filesHistory + q({ path, limit })),
  search: (query, path = '/') => fetchJSON(API_CONFIG.endpoints.filesSearch + q({ q: query, path })),
}

// Pages of the workspace: pages/<name>/index.html in the user's home, and the
// bridge a page uses from its sandboxed frame. Paths of the bridge are relative
// to the page's folder; the server keeps them inside it.
const pageUrl = (name) => `/api/chats/pages/${encodeURIComponent(name)}`
export const pagesApi = {
  list: () => fetchJSON('/api/chats/pages'),
  get: (name) => fetchJSON(pageUrl(name)),
  read: (name, path) => fetchJSON(`${pageUrl(name)}/file${q({ path })}`),
  // An image of the page as base64, for the UI to put into the page.
  readImage: (name, path) => fetchJSON(`${pageUrl(name)}/file${q({ path, encoding: 'base64' })}`),
  write: (name, path, content, base) => fetchJSON(`${pageUrl(name)}/file`, {
    method: 'PUT', body: JSON.stringify({ path, content, ...(base ? { base } : {}) }),
  }),
  files: (name, dir) => fetchJSON(`${pageUrl(name)}/files${q({ dir })}`),
  // page.json of one of your pages, written as a file of your home: the page's
  // own file route refuses it, since it is code of the page. base is the
  // version read before; 0 creates the file.
  writeMeta: (name, content, base) => filesApi.upload(`/pages/${name}/page.json`, new Blob([content], { type: 'application/json' }), { base: base || undefined }),
  // A page that others may edit runs only after its owner allowed the version
  // (the trust sheet): allow records it, stopAllowing takes it back.
  allow: (name, hash, once = false) => fetchJSON(`${pageUrl(name)}/consent`, { method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': name }, body: JSON.stringify({ hash, ...(once ? { once: true } : {}) }) }),
  stopAllowing: (name) => fetchJSON(`${pageUrl(name)}/consent`, { method: 'DELETE', headers: { 'X-LocalAI-Confirm': name } }),
  // The bridge calls of such a page, which name the version that runs and,
  // for a visit allowed once, the visit token. frame is {hash, token}.
  frame: (name, frame) => {
    const headers = frameHeaders(frame)
    return {
      read: (path) => fetchJSON(`${pageUrl(name)}/file${q({ path })}`, { headers }),
      readImage: (path) => fetchJSON(`${pageUrl(name)}/file${q({ path, encoding: 'base64' })}`, { headers }),
      write: (path, content, base) => fetchJSON(`${pageUrl(name)}/file`, { method: 'PUT', headers, body: JSON.stringify({ path, content, ...(base ? { base } : {}) }) }),
      list: async (dir) => (await fetchJSON(`${pageUrl(name)}/files${q({ dir })}`, { headers })).entries || [],
      send: (text, chatId, model) => fetchJSON(`${pageUrl(name)}/chat`, { method: 'POST', headers, body: JSON.stringify({ text, ...(chatId ? { chat_id: chatId } : {}), ...(model ? { model } : {}) }) }),
    }
  },
  // chatId empty: the page's own chat; model is used when that chat is new.
  send: (name, text, chatId, model) => postJSON(`${pageUrl(name)}/chat`, {
    text, ...(chatId ? { chat_id: chatId } : {}), ...(model ? { model } : {}),
  }),
  // The AI calls of a page and the grants the owner publishes for it (author
  // mode). grants answers {hash, declared, published}; publishGrant binds the grant
  // to the version named by its hash (409 when the page changed); revokeGrant takes effect on the next call.
  // The grant routes take only the owner's own browser session, which sends
  // X-LocalAI-Confirm with the page name. A grant without an id (chat) has the
  // revoke route without it.
  grants: (name) => fetchJSON(`${pageUrl(name)}/grants`, { headers: { 'X-LocalAI-Confirm': name } }),
  publishGrant: (name, grant) => fetchJSON(`${pageUrl(name)}/grants/published`, {
    method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': name }, body: JSON.stringify(grant),
  }),
  revokeGrant: (name, kind, id) => fetchJSON(
    `${pageUrl(name)}/grants/published/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
    { method: 'DELETE', headers: { 'X-LocalAI-Confirm': name } },
  ),
  // body is {kind, id, request}; frame is {hash, token} as for the bridge calls.
  // Every AI call of a page goes here, a viewer-mode model too: the server
  // keeps only what a page may set and runs the call as the viewer.
  aiCall: (name, frame, body, signal) => postStream(`${pageUrl(name)}/ai`, body, { headers: frameHeaders(frame), signal }),
  // An error that the page's script threw, for the assistant to read later.
  reportError: (name, error) => postJSON(`${pageUrl(name)}/errors`, error),
  starters: () => fetchJSON('/api/chats/page-starters'),
  copyStarter: (id) => postJSON(`/api/chats/page-starters/${encodeURIComponent(id)}/copy`, {}),
}

// The pages of the user's shared folders. A shared page runs only after the
// user allowed its version; every bridge call names the version that runs
// (hash) and, for a visit allowed once, the visit token.
const sharedUrl = (folder, name) => `/api/chats/shared-pages/${encodeURIComponent(folder)}/${encodeURIComponent(name)}`
const frameHeaders = ({ hash, token }) => ({
  'Content-Type': 'application/json',
  'X-LocalAI-Page-Hash': hash || '',
  ...(token ? { 'X-LocalAI-Page-Visit': token } : {}),
})
export const sharedPagesApi = {
  list: () => fetchJSON('/api/chats/shared-pages'),
  get: (folder, name) => fetchJSON(sharedUrl(folder, name)),
  // opts is once (a boolean, for one visit) or {once, embed}: embed also
  // allows the version on Home and in the slots, where it runs without a click.
  allow: (folder, name, hash, opts) => {
    const { once = false, embed = false } = typeof opts === 'object' && opts ? opts : { once: !!opts }
    return fetchJSON(`${sharedUrl(folder, name)}/consent`, {
      method: 'PUT', body: JSON.stringify({ hash, ...(once ? { once: true } : {}), ...(embed && !once ? { embed: true } : {}) }),
    })
  },
  revoke: (folder, name) => fetchJSON(`${sharedUrl(folder, name)}/consent`, { method: 'DELETE' }),
  // frame is {hash, token}: the version the frame runs and its visit token.
  read: (folder, name, frame, path) => fetchJSON(`${sharedUrl(folder, name)}/file${q({ path })}`, { headers: frameHeaders(frame) }),
  readImage: (folder, name, frame, path) => fetchJSON(`${sharedUrl(folder, name)}/file${q({ path, encoding: 'base64' })}`, { headers: frameHeaders(frame) }),
  write: (folder, name, frame, path, content, base) => fetchJSON(`${sharedUrl(folder, name)}/file`, {
    method: 'PUT', headers: frameHeaders(frame), body: JSON.stringify({ path, content, ...(base ? { base } : {}) }),
  }),
  files: (folder, name, frame, dir) => fetchJSON(`${sharedUrl(folder, name)}/files${q({ dir })}`, { headers: frameHeaders(frame) }),
  aiCall: (folder, name, frame, body, signal) => postStream(`${sharedUrl(folder, name)}/ai`, body, { headers: frameHeaders(frame), signal }),
  send: (folder, name, frame, text, chatId, model) => fetchJSON(`${sharedUrl(folder, name)}/chat`, {
    method: 'POST', headers: frameHeaders(frame), body: JSON.stringify({ text, ...(chatId ? { chat_id: chatId } : {}), ...(model ? { model } : {}) }),
  }),
}

// Shared folders: /shared/<name> folders an administrator shares with users
// (or @everyone), each member with the mode read or write.
const sharedFolderUrl = (id) => `/api/chats/admin/shared-folders/${encodeURIComponent(id)}`
export const sharedFoldersApi = {
  mine: () => fetchJSON('/api/chats/shared-folders'),
  list: () => fetchJSON('/api/chats/admin/shared-folders'),
  create: (name) => fetchJSON('/api/chats/admin/shared-folders', { method: 'POST', body: JSON.stringify({ name }) }),
  rename: (id, name) => fetchJSON(sharedFolderUrl(id), { method: 'PATCH', body: JSON.stringify({ name }) }),
  remove: (id) => fetchJSON(sharedFolderUrl(id), { method: 'DELETE' }),
  restore: (rev) => fetchJSON('/api/chats/admin/shared-folders/restore', { method: 'POST', body: JSON.stringify({ rev }) }),
  setMember: (id, principal, mode) => fetchJSON(`${sharedFolderUrl(id)}/members/${encodeURIComponent(principal)}`, {
    method: 'PUT', body: JSON.stringify({ mode }),
  }),
  removeMember: (id, principal) => fetchJSON(`${sharedFolderUrl(id)}/members/${encodeURIComponent(principal)}`, { method: 'DELETE' }),
}

// Chat skills: folders with a SKILL.md in four layers, switched per chat.
const enc2 = encodeURIComponent
// The query of the draft lists: the model and the agent of the new chat.
// switches (draft add-ons only) are the draft's choices so far, as the create
// request takes them: addons_off, builtins_off and builtins_on, arrays of names.
function draftQuery(model, agentId, switches) {
  const q = new URLSearchParams()
  if (model) q.set('model', model)
  if (agentId) q.set('agent_id', agentId)
  for (const k of ['addons_off', 'mcp_off', 'builtins_off', 'builtins_on']) {
    if (switches?.[k]?.length) q.set(k, switches[k].join(','))
  }
  // The connections enabled for each add-on: one addon:binding pair per binding.
  const picked = Object.entries(switches?.connections || {}).flatMap(([addon, ids]) => [].concat(ids || []).filter(Boolean).map((id) => `${addon}:${id}`))
  if (picked.length) q.set('connections', picked.join(','))
  const s = q.toString()
  return s ? `?${s}` : ''
}

const refQuery = (ref) => (ref.addon ? `?addon=${enc2(ref.addon)}` : ref.agent ? `?agent=${enc2(ref.agent)}` : ref.project ? `?project=${enc2(ref.project)}` : '')
export const chatSkillsApi = {
  // agents: also list the skills of your saved agents (the Skills page); a
  // chat's own list has the layer of its agent already.
  // project: the skills of that project's own layer (layer=project&project=<id>).
  list: (chat, { agents = false, project = '' } = {}) => fetchJSON(`/api/chats/skills${chat ? `?chat=${enc2(chat)}` : agents ? '?agents=true' : project ? `?layer=project&project=${enc2(project)}` : ''}`),
  // ref names the owner of a skill of the addon layer ({ addon }) or of the
  // agent layer ({ agent }): see skillRef in utils/chatSkills.js.
  get: (layer, name, ref = {}) => fetchJSON(`/api/chats/skills/${enc2(layer)}/${enc2(name)}${refQuery(ref)}`),
  create: (body) => postJSON('/api/chats/skills', body),
  // Skills in the Agent Skills format, from a zip file: { skills: [{ name, description, files, bytes, scripts }], rev }.
  importZip: async (file) => {
    const form = new FormData()
    form.append('file', file, file.name)
    return handleResponse(await fetch(apiUrl('/api/chats/skills/import'), { method: 'POST', body: form }))
  },
  // The skill as a zip file in the Agent Skills layout, as a Blob.
  exportZip: async (name) => (await handleResponse(await fetch(apiUrl(`/api/chats/skills/personal/${enc2(name)}/export`)))).blob(),
  update: (layer, name, body, ref = {}) => fetchJSON(`/api/chats/skills/${enc2(layer)}/${enc2(name)}${refQuery(ref)}`, { method: 'PUT', body: JSON.stringify(body) }),
  remove: (layer, name, ref = {}) => fetchJSON(`/api/chats/skills/${enc2(layer)}/${enc2(name)}${refQuery(ref)}`, { method: 'DELETE' }),
  setOff: (chat, off) => fetchJSON(`/api/chats/${enc2(chat)}/skills`, { method: 'PUT', body: JSON.stringify({ off }) }),
}

// Chat add-ons: the add-ons whose tools a chat may use, switched per chat.
export const chatAddonsApi = {
  list: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/addons`),
  // The add-ons of a chat that does not exist yet, on model with the agent.
  // switches: the draft's choices ({addons_off, builtins_off, builtins_on}), so the
  // commands state answers for them (see draftListSwitches).
  draft: (model, agentId, switches) => fetchJSON(`/api/chats/draft/addons${draftQuery(model, agentId, switches)}`),
  setOff: (chat, off) => fetchJSON(`/api/chats/${enc2(chat)}/addons`, { method: 'PUT', body: JSON.stringify({ off }) }),
  // The connections the chat may use for an add-on that runs with a credential
  // (binding IDs); an empty list clears the choice. The answer is the add-on list.
  setConnections: (chat, addon, connections) => fetchJSON(`/api/chats/${enc2(chat)}/connections`, { method: 'PUT', body: JSON.stringify({ addon, connections }) }),
}

// Where the data of a chat can go (local, tools or remote) and why. A chat
// that does not exist yet is read with the model, the agent and the switches
// of the composer.
export const chatReachApi = {
  get: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/reach`),
  draft: (model, agentId, switches) => fetchJSON(`/api/chats/draft/reach${draftQuery(model, agentId, switches)}`),
}

// The built-in bash on this machine: the answer to the card that asks before a
// command runs (decision once or deny).
export const chatHostExecApi = {
  consent: (chat, id, decision) => fetchJSON(`/api/chats/${enc2(chat)}/host-exec/consent`, { method: 'POST', body: JSON.stringify({ id, decision }) }),
}

// The network of a chat's isolated commands: its preset, rules and cards, for
// the chat's owner; the settings and the audit, for administrators.
const destinationDenialPath = (chat, host, port, provider) =>
  `/api/chats/${enc2(chat)}/egress/destination-denials/${enc2(host)}/${enc2(String(port))}?provider=${enc2(provider)}`

export const chatEgressApi = {
  get: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/egress`),
  draft: (model, agentId) => fetchJSON(`/api/chats/draft/egress${draftQuery(model, agentId)}`),
  setPreset: (chat, preset) => fetchJSON(`/api/chats/${enc2(chat)}/egress`, { method: 'PUT', body: JSON.stringify({ preset }) }),
  denyDestination: (chat, host, port, provider) => fetchJSON(destinationDenialPath(chat, host, port, provider), { method: 'PUT' }),
  removeDestinationDenial: (chat, host, port, provider) => fetchJSON(destinationDenialPath(chat, host, port, provider), { method: 'DELETE' }),
  deleteRule: (chat, host, port) => fetchJSON(`/api/chats/${enc2(chat)}/egress/rules/${enc2(host)}/${enc2(String(port))}`, { method: 'DELETE' }),
  consent: (chat, id, decision) => fetchJSON(`/api/chats/${enc2(chat)}/egress/consent`, { method: 'POST', body: JSON.stringify({ id, decision }) }),
  admin: () => fetchJSON('/api/chats/admin/egress'),
  events: (params = {}) => fetchJSON(`/api/chats/admin/egress/events${q(params)}`),
}

// The sandbox profiles: the environment a chat's isolated commands run in.
// get/set are the chat's own choice; list is what any user may pick from (and
// the default); admin is the administrator's view with the limits and images;
// prepare asks for the image of a custom profile now (202, no body).
export const chatSandboxProfileApi = {
  get: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/sandbox-profile`),
  set: (chat, profile) => fetchJSON(`/api/chats/${enc2(chat)}/sandbox-profile`, { method: 'PUT', body: JSON.stringify({ profile }) }),
  list: () => fetchJSON('/api/chats/sandbox-profiles'),
  admin: () => fetchJSON('/api/chats/admin/sandbox-profiles'),
  prepare: (id) => fetchJSON(`/api/chats/admin/sandbox-profiles/${enc(id)}/prepare`, { method: 'POST' }),
}

// Where the commands of a chat run: in the add-on that isolates them, or, for
// an administrator who chose so for this chat only, on this machine. get/set
// are the chat's own choice; draft is what a chat that does not exist yet may
// choose.
export const chatHostCommandsApi = {
  get: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/host-commands`),
  set: (chat, enabled) => fetchJSON(`/api/chats/${enc2(chat)}/host-commands`, { method: 'PUT', body: JSON.stringify({ enabled }) }),
  draft: () => fetchJSON('/api/chats/host-commands'),
}

// The built-in chat tools an add-on may replace (Settings > Tools) and the
// audit of the commands run on this machine. Administrators only.
export const chatBuiltinToolsApi = {
  list: () => fetchJSON('/api/chats/admin/tools'),
  events: (limit = 100) => fetchJSON(`/api/chats/admin/host-exec/events?limit=${limit}`),
  // Runs the query with each search provider of the saved settings.
  testWebSearch: (query) => fetchJSON('/api/chats/admin/web/test', { method: 'POST', body: JSON.stringify({ query }) }),
}

// The MCP servers that a model's own configuration names (it connects to them to
// list their tools, through the sessions the chat reuses).
export const modelMCPServersApi = {
  list: (model) => fetchJSON(`/v1/mcp/servers/${enc2(model)}`),
}

// MCP connectors: the MCP servers a user defines for their chats. Tokens,
// headers and environments only go in; the server never returns them.
export const chatMCPConnectorsApi = {
  oauthStart: (id) => postJSON(`/api/chats/mcp-connectors/${enc2(id)}/oauth/start`, {}),
  oauthDisconnect: (id) => postJSON(`/api/chats/mcp-connectors/${enc2(id)}/oauth/disconnect`, {}),
  list: () => fetchJSON('/api/chats/mcp-connectors'),
  create: (body) => postJSON('/api/chats/mcp-connectors', body),
  update: (id, body) => fetchJSON(`/api/chats/mcp-connectors/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  remove: (id) => fetchJSON(`/api/chats/mcp-connectors/${enc2(id)}`, { method: 'DELETE' }),
  enable: (id) => postJSON(`/api/chats/mcp-connectors/${enc2(id)}/enable`, {}),
  disable: (id) => postJSON(`/api/chats/mcp-connectors/${enc2(id)}/disable`, {}),
  test: (id) => postJSON(`/api/chats/mcp-connectors/${enc2(id)}/test`, {}),
}

// Projects: a folder of files and memory with tool defaults and chats.
// putMemory replaces one memory file; setChatProject moves a chat into a
// project (null takes it out); setChatPulled sets the other projects it reads.
export const chatProjectsApi = {
  list: () => fetchJSON('/api/chats/projects'),
  create: (body) => postJSON('/api/chats/projects', body),
  get: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}`),
  update: (id, body) => fetchJSON(`/api/chats/projects/${enc2(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}`, { method: 'DELETE' }),
  archive: (id) => postJSON(`/api/chats/projects/${enc2(id)}/archive`, {}),
  restore: (id) => postJSON(`/api/chats/projects/${enc2(id)}/restore`, {}),
  memory: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/memory`),
  putMemory: (id, file, content) => fetchJSON(`/api/chats/projects/${enc2(id)}/memory/${enc2(file)}`, { method: 'PUT', body: JSON.stringify({ content }) }),
  chats: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/chats`),
  // The agents created from the project: { agents: [{ id, name, description,
  // model, unavailable, files_mode, memory_write }] }.
  agents: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/agents`),
  // The messaging connections that answer as an agent of the project:
  // { connections: [{ id, kind, name, agent_id, agent_name, enabled }] }. No token.
  connections: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/connections`),
  // The triggers of the project's agents: { triggers: [{ id, name, kind,
  // agent_id, agent_name, schedule, folder, enabled, next }] }.
  triggers: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/triggers`),
  // The loops that have not ended, in chats of the project's agents: { loops: [{ id, chat_id, chat_title, prompt, state }] }.
  loops: (id) => fetchJSON(`/api/chats/projects/${enc2(id)}/loops`),
  // The projects other people share with you: { projects: [{ ref, name,
  // description, status, mode, owner_name, error }] }. The ref is "s:<number>"
  // and is the only identity; it is encoded in a path. sharedMemory is
  // { index, files: [names] }.
  shared: () => fetchJSON('/api/chats/projects/shared'),
  sharedGet: (ref) => fetchJSON(`/api/chats/projects/shared/${enc2(ref)}`),
  sharedMemory: (ref) => fetchJSON(`/api/chats/projects/shared/${enc2(ref)}/memory`),
  setChatProject: (chat, projectId) => fetchJSON(`/api/chats/${enc2(chat)}/project`, { method: 'PUT', body: JSON.stringify({ project_id: projectId || '' }) }),
  setChatPulled: (chat, projectIds) => fetchJSON(`/api/chats/${enc2(chat)}/projects`, { method: 'PUT', body: JSON.stringify({ project_ids: projectIds || [] }) }),
}

// The built-in tool groups (such as web), the MCP servers and the connectors of
// a chat, with their switches. The add-ons have their own calls above.
export const chatToolsApi = {
  list: (chat) => fetchJSON(`/api/chats/${enc2(chat)}/tools`),
  // The tools of a chat that does not exist yet, on model with the agent.
  // switches: the add-ons switched off in the composer (addons_off), which free room under the add-on tool cap.
  draft: (model, agentId, switches) => fetchJSON(`/api/chats/draft/tools${draftQuery(model, agentId, switches)}`),
  // What the form of a saved agent offers on model: the same list with the
  // connectors for agents only, which a chat with no agent does not get.
  agentDraft: (model) => fetchJSON(`/api/chats/draft/tools?${new URLSearchParams({ for: 'agent', ...(model && { model }) })}`),
  setMcpOff: (chat, off) => fetchJSON(`/api/chats/${enc2(chat)}/mcp`, { method: 'PUT', body: JSON.stringify({ off }) }),
  // on lists the opt-in groups that are on (saved_agents); omit it to keep them.
  setBuiltinsOff: (chat, off, on) => fetchJSON(`/api/chats/${enc2(chat)}/builtins`, { method: 'PUT', body: JSON.stringify(on ? { off, on } : { off }) }),
}

// Saved agents: instructions and exact lists of what a chat may use.
export const chatAgentsApi = {
  list: () => fetchJSON('/api/chats/agents'),
  get: (id) => fetchJSON(`/api/chats/agents/${enc2(id)}`),
  create: (body) => postJSON('/api/chats/agents', body),
  update: (id, body) => fetchJSON(`/api/chats/agents/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  // memory says what to do with the agent's own notes: keep (the default) or delete.
  // force deletes an agent that automations use (automations lists them).
  // A paused agent starts no new run; only these two change the flag.
  pause: (id) => postJSON(`/api/chats/agents/${enc2(id)}/pause`, {}),
  resume: (id) => postJSON(`/api/chats/agents/${enc2(id)}/resume`, {}),
  remove: (id, memory, force) => fetchJSON(`/api/chats/agents/${enc2(id)}${q({ memory, force: force ? 'true' : undefined })}`, { method: 'DELETE' }),
  automations: (id) => fetchJSON(`/api/chats/agents/${enc2(id)}/automations`),
  // Moves the agent to another project, or out of its project (project_id ''):
  // the only way to change the project of a saved agent. With dry_run true the
  // answer is the report of what the move touches and nothing is written.
  moveProject: (id, body) => fetchJSON(`/api/chats/agents/${enc2(id)}/project`, { method: 'PUT', body: JSON.stringify(body) }),
  // The agent file of the server (kind localai-agent). Import takes it, the
  // body of a create, or an export of the old agents; it always makes a new
  // agent and says in `warnings` what it changed.
  exportFile: (id) => fetchJSON(`/api/chats/agents/${enc2(id)}/export`),
  // params are query parameters: project_id or create_project=true map a file
  // of a project agent to a project. The mapping is never part of the file.
  importFile: (data, params) => postJSON(`/api/chats/agents/import${q(params || {})}`, data),
  // The builtin grants an agent can hold: { grants: [{ name, title, description, sensitive }] }.
  builtinGrants: () => fetchJSON('/api/chats/agents/builtin-grants'),
  // The resources of one add-on you may give an agent, with the add-on's own
  // word for them: { addon_id, noun, noun_plural, language, items: [{ id, name, role }], truncated }.
  addonResources: (addon) => fetchJSON(`/api/chats/agents/addons/${enc2(addon)}/resources`),
  templates: () => fetchJSON('/api/chats/agents/templates'),
  fromTemplate: (id, name) => postJSON(`/api/chats/agents/templates/${enc2(id)}/create`, name ? { name } : {}),
  runs: (id, limit) => fetchJSON(`/api/chats/agents/${enc2(id)}/runs${q({ limit })}`),
  // Sharing (kind agent): the ID of your agent in /api/shares, made on the
  // first call; what your agent uses; what an agent you may use needs.
  shareRef: (id) => postJSON(`/api/chats/agents/${enc2(id)}/share`, {}),
  references: (id) => fetchJSON(`/api/chats/agents/${enc2(id)}/references`),
  needs: (id) => fetchJSON(`/api/chats/agents/${enc2(id)}/needs`),
}

// The administrator's view of every user's agents, triggers and connectors.
export const chatAdminApi = {
  agents: () => fetchJSON('/api/chats/admin/agents'),
  deleteAgent: (id) => fetchJSON(`/api/chats/admin/agents/${enc2(id)}`, { method: 'DELETE' }),
  triggers: () => fetchJSON('/api/chats/admin/triggers'),
  triggerRuns: (id) => fetchJSON(`/api/chats/admin/triggers/${enc2(id)}/runs`),
  disableTrigger: (id) => postJSON(`/api/chats/admin/triggers/${enc2(id)}/disable`, {}),
  deleteTrigger: (id) => fetchJSON(`/api/chats/admin/triggers/${enc2(id)}`, { method: 'DELETE' }),
  workflows: () => fetchJSON('/api/chats/admin/workflows'),
  workflowRuns: (id) => fetchJSON(`/api/chats/admin/workflows/${enc2(id)}/runs`),
  disableWorkflow: (id) => postJSON(`/api/chats/admin/workflows/${enc2(id)}/disable`, {}),
  deleteWorkflow: (id) => fetchJSON(`/api/chats/admin/workflows/${enc2(id)}`, { method: 'DELETE' }),
  connectors: () => fetchJSON('/api/chats/admin/connectors'),
  disableConnector: (id) => postJSON(`/api/chats/admin/connectors/${enc2(id)}/disable`, {}),
  deleteConnector: (id) => fetchJSON(`/api/chats/admin/connectors/${enc2(id)}`, { method: 'DELETE' }),
}

// Agent tasks and their jobs (the mcp_jobs feature): a prompt template run in
// the background by a model or a saved agent, from the page or over the API.
export const agentJobsApi = {
  tasks: (allUsers) => fetchJSON(`/api/agent/tasks${q({ all_users: allUsers ? 'true' : undefined })}`),
  task: (id) => fetchJSON(`/api/agent/tasks/${enc2(id)}`),
  createTask: (task) => postJSON('/api/agent/tasks', task),
  updateTask: (id, task) => fetchJSON(`/api/agent/tasks/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(task) }),
  deleteTask: (id) => fetchJSON(`/api/agent/tasks/${enc2(id)}`, { method: 'DELETE' }),
  run: (taskId, parameters) => postJSON('/api/agent/jobs/execute', { task_id: taskId, parameters: parameters || {} }),
  jobs: ({ taskId, status, limit, allUsers } = {}) => fetchJSON(`/api/agent/jobs${q({ task_id: taskId, status, limit, all_users: allUsers ? 'true' : undefined })}`),
  job: (id) => fetchJSON(`/api/agent/jobs/${enc2(id)}`),
  cancel: (id) => postJSON(`/api/agent/jobs/${enc2(id)}/cancel`, {}),
  rerun: (id) => postJSON(`/api/agent/jobs/${enc2(id)}/rerun`, {}),
  deleteJob: (id) => fetchJSON(`/api/agent/jobs/${enc2(id)}`, { method: 'DELETE' }),
}

// The messaging connectors. The add-on of a platform adds and edits bindings
// through the same routes; this page only lists them and switches them on or off.
export const chatConnectorsApi = {
  list: () => fetchJSON('/api/chats/connectors'),
  kinds: () => fetchJSON('/api/chats/connectors/kinds'),
  create: (body) => postJSON('/api/chats/connectors', body),
  enable: (id) => postJSON(`/api/chats/connectors/${enc2(id)}/enable`, {}),
  disable: (id) => postJSON(`/api/chats/connectors/${enc2(id)}/disable`, {}),
  // What each kind of sender may do on a connection, for the state in the body
  // (agent_id, caps, allow...). Writes nothing; fields left out keep the saved value.
  accessPreview: (id, body) => postJSON(`/api/chats/connectors/${enc2(id)}/access/preview`, body || {}),
  // Where the messages for the owner go, and the chats the host knows for the
  // connection: { notify_chat, using_chat, using_source, choices: [{ chat, name, source, direct }] }.
  // setNotify chooses one of those chats (the person's own session; an add-on cannot).
  notify: (id) => fetchJSON(`/api/chats/connectors/${enc2(id)}/notify`),
  setNotify: (id, chat) => fetchJSON(`/api/chats/connectors/${enc2(id)}/notify`, { method: 'PUT', body: JSON.stringify({ chat }) }),
  // Verifying a person: a code that they send to the bot from their account,
  // then "This is me" on the verified account.
  pair: (id) => postJSON(`/api/chats/connectors/${enc2(id)}/pairing`, {}),
  setMe: (id, sender, me) => fetchJSON(`/api/chats/connectors/${enc2(id)}/paired/${enc2(sender)}`, { method: 'PUT', body: JSON.stringify({ me }) }),
  // Makes a binding of the caller shareable: { resource_id, shared_with }, the
  // ID of the binding in /api/shares/connection (sharesApi).
  share: (id) => postJSON(`/api/chats/connectors/${enc2(id)}/share`, {}),
  // The login of a binding that uses OAuth: start gives { authorize_url,
  // expires } to send the browser to; disconnect gives { revoked }, false when
  // the service did not confirm the revocation.
  oauthStart: (id, body) => postJSON(`/api/chats/connectors/${enc2(id)}/oauth/start`, body || {}),
  oauthDisconnect: (id) => postJSON(`/api/chats/connectors/${enc2(id)}/oauth/disconnect`, {}),
}

// The OAuth client of an add-on (administrators). Saving approves the login
// the add-on declares, for the digest the form showed; the secret is
// write-only and no answer carries it.
export const chatOAuthClientsApi = {
  get: (addonId) => fetchJSON(`/api/chats/admin/oauth-clients/${enc2(addonId)}`),
  save: (addonId, body) => fetchJSON(`/api/chats/admin/oauth-clients/${enc2(addonId)}`, { method: 'PUT', body: JSON.stringify(body) }),
}

// Triggers: work that starts by itself, as the user, in a new chat.
// The one list of what starts by itself, and what an automation is built from.
export const automationsApi = {
  list: () => fetchJSON('/api/chats/automations'),
  catalog: (lang) => fetchJSON(`/api/chats/automations/catalog${q({ lang })}`),
  exportTrigger: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}/export`),
  exportWorkflow: (id) => fetchJSON(`/api/chats/workflows/${enc2(id)}/export`),
  importFile: (file, setup) => postJSON('/api/chats/automations/import', { file, setup }),
  // The values of the setup choices and the user-defined fields of one event.
  describe: (body, lang) => postJSON(`/api/chats/automations/catalog/describe${q({ lang })}`, body),
  sample: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}/sample`),
  waitSample: (id) => postJSON(`/api/chats/triggers/${enc2(id)}/sample`, {}),
  forgetSample: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}/sample`, { method: 'DELETE' }),
}

// Workflows: automations with steps. A save keeps the problems with the
// workflow; turning one on that has problems, or a graph that cannot be
// stored, is 400 with { problems }. A replace sends the version read: an
// older one is 409.
//   list()                 -> { workflows: [Workflow] }
//   get(id)                -> Workflow (with problems)
//   create(body)/update(id, body) -> { workflow }
//   run(id, input)         -> Run (queued); works while the workflow is off
//   testStep(id, step, inputs) -> { outputs, skip }
//   runs(id, limit)        -> { runs: [Run] }, newest first
//   run detail: getRun(rid) -> { run, steps: [StepRun] }
//   eventsUrl(rid)         -> the server-sent events of a run (event "event", id = seq)
export const workflowsApi = {
  list: () => fetchJSON('/api/chats/workflows'),
  create: (body) => postJSON('/api/chats/workflows', body),
  // The workflow as a save would see it, stored nowhere: { problems, steps: [{ approval, risky }] }.
  check: (body) => postJSON('/api/chats/workflows/check', body),
  update: (id, body) => fetchJSON(`/api/chats/workflows/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  remove: (id) => fetchJSON(`/api/chats/workflows/${enc2(id)}`, { method: 'DELETE' }),
  enable: (id) => postJSON(`/api/chats/workflows/${enc2(id)}/enable`, {}),
  disable: (id) => postJSON(`/api/chats/workflows/${enc2(id)}/disable`, {}),
  run: (id, input) => postJSON(`/api/chats/workflows/${enc2(id)}/run`, input ? { input } : {}),
  testStep: (id, step, inputs) => postJSON(`/api/chats/workflows/${enc2(id)}/steps/${enc2(step)}/test`, { inputs: inputs || {} }),
  runs: (id, limit = 50) => fetchJSON(`/api/chats/workflows/${enc2(id)}/runs${q({ limit })}`),
  getRun: (rid) => fetchJSON(`/api/chats/workflows/runs/${enc2(rid)}`),
  stopRun: (rid) => postJSON(`/api/chats/workflows/runs/${enc2(rid)}/stop`, {}),
  eventsUrl: (rid) => apiUrl(`/api/chats/workflows/runs/${enc2(rid)}/events`),
}

export const chatTriggersApi = {
  list: () => fetchJSON('/api/chats/triggers'),
  create: (body) => postJSON('/api/chats/triggers', body),
  update: (id, body) => fetchJSON(`/api/chats/triggers/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  remove: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}`, { method: 'DELETE' }),
  enable: (id) => postJSON(`/api/chats/triggers/${enc2(id)}/enable`, {}),
  disable: (id) => postJSON(`/api/chats/triggers/${enc2(id)}/disable`, {}),
  run: (id) => postJSON(`/api/chats/triggers/${enc2(id)}/run`, {}),
  // A new secret for an event trigger: { secret }. The old one stops working at once; the new one is shown once.
  rotateSecret: (id) => postJSON(`/api/chats/triggers/${enc2(id)}/secret`, {}),
  runs: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}/runs`),
  preview: (when, tz) => fetchJSON(`/api/chats/triggers/preview${q({ when, tz, n: 3 })}`),
  // Where a trigger can report: { connections: [{ id, kind, kind_title, addon, name, enabled, can_receive_reports, talkback_allowed,
  // channels: [{ id, label, current }], reason }], from_chat, connectors_off }. trigger marks the channel it reports to now.
  destinations: (agentId, trigger) => fetchJSON(`/api/chats/triggers/destinations${q({ agent_id: agentId, trigger })}`),
  proposals: (chat) => fetchJSON(`/api/chats/triggers/proposals${q({ chat })}`),
  // One proposal and what became of it: { state: pending|accepted|declined|expired|undone, trigger, answered_at, can_undo, undo_blocked }.
  proposal: (id) => fetchJSON(`/api/chats/triggers/proposals/${enc2(id)}`),
  undoProposal: (id) => postJSON(`/api/chats/triggers/proposals/${enc2(id)}/undo`, {}),
  reopenProposal: (id) => postJSON(`/api/chats/triggers/proposals/${enc2(id)}/reopen`, {}),
  confirm: (id, timeZone) => postJSON(`/api/chats/triggers/proposals/${enc2(id)}/confirm`, timeZone ? { time_zone: timeZone } : {}),
  dismiss: (id) => fetchJSON(`/api/chats/triggers/proposals/${enc2(id)}`, { method: 'DELETE' }),
  editProposal: (id, body) => fetchJSON(`/api/chats/triggers/proposals/${enc2(id)}`, { method: 'PUT', body: JSON.stringify(body) }),
  // A change a model asked for in a chat and what became of it: { id, op, state, before, after, fields, can_undo, undo_blocked, stale, last_run }.
  change: (id) => fetchJSON(`/api/chats/triggers/changes/${enc2(id)}`),
  applyChange: (id) => postJSON(`/api/chats/triggers/changes/${enc2(id)}/apply`, {}),
  undoChange: (id) => postJSON(`/api/chats/triggers/changes/${enc2(id)}/undo`, {}),
  dismissChange: (id) => fetchJSON(`/api/chats/triggers/changes/${enc2(id)}`, { method: 'DELETE' }),
  // The add-ons a watch can watch: { sources: [{ id, title, events: [{ type, lifecycle, label }] }] }.
  sources: (lang) => fetchJSON(`/api/chats/triggers/sources${q({ lang })}`),
  // The reminders of a watch, soonest first: { reminders: [{ id, title, link, task, due, start, item_time, all_day,
  // offset_minutes, lead_minutes, at, snoozed_to, skipped, adjusted, snoozable }] }.
  reminders: (id) => fetchJSON(`/api/chats/triggers/${enc2(id)}/reminders`),
  // Snooze, skip, re-time or change the task of a reminder; send the old values back to undo. source is the add-on
  // whose page asks: the server then refuses a reminder of a watch on another add-on.
  patchReminder: (id, rid, body, source) => fetchJSON(`/api/chats/triggers/${enc2(id)}/reminders/${enc2(rid)}${q({ source })}`, { method: 'PATCH', body: JSON.stringify(body) }),
  // The reminders of your watches for the items of one add-on: { reminders: [{ item_id, watch_id, id, due, ... }] }.
  sourceReminders: (source) => fetchJSON(`/api/chats/triggers/reminders${q({ source })}`),
}

// The changes a model proposed to your memory, profile and other files, and
// the notes the host puts in the prompt. confirm may carry the person's own
// text, which is written in place of the proposed one.
export const chatChangesApi = {
  list: (status) => fetchJSON(`/api/chats/changes${q({ status })}`),
  get: (id) => fetchJSON(`/api/chats/changes/${enc2(id)}`),
  confirm: (id, content) => postJSON(`/api/chats/changes/${enc2(id)}/confirm`, content === undefined ? {} : { content }),
  // A delivery change is confirmed by the person's own tab only: it names the proposal.
  confirmDelivery: (id) => fetchJSON(`/api/chats/changes/${enc2(id)}/confirm`, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-LocalAI-Confirm': id }, body: '{}' }),
  dismiss: (id) => postJSON(`/api/chats/changes/${enc2(id)}/dismiss`, {}),
  undo: (id) => postJSON(`/api/chats/changes/${enc2(id)}/undo`, {}),
  contextFiles: () => fetchJSON('/api/chats/context-files'),
}

// The requests of automations that wait for a person: list them, approve
// (with edited inputs when the step allows it) or reject. The first answer counts.
export const chatApprovalsApi = {
  list: () => fetchJSON('/api/chats/approvals'),
  approve: (id, edited) => postJSON(`/api/chats/approvals/${enc2(id)}/approve`, edited === undefined ? {} : { edited }),
  reject: (id) => postJSON(`/api/chats/approvals/${enc2(id)}/reject`, {}),
}

// Your memory choices: the On or Off switch for all chats, and how a note is
// saved. exportUrl is the address that downloads the notes as a zip file.
export const chatMemoryApi = {
  get: () => fetchJSON('/api/chats/memory'),
  set: (body) => fetchJSON('/api/chats/memory', { method: 'PUT', body: JSON.stringify(body) }),
  exportUrl: (scope, key) => apiUrl(`/api/chats/memory/export${q({ scope, key })}`),
  // Asks the provider that serves to forget notes; with no scope it forgets
  // everything the provider keeps. Answers { done, proposal }.
  forget: (scope, key) => fetchJSON(`/api/chats/memory${q({ scope, key })}`, { method: 'DELETE' }),
}

// The provider slots: a job the host does itself and lets an add-on do in its
// place. The slot is a path segment, so it is escaped.
export const chatProvidersApi = {
  list: () => fetchJSON('/api/chats/providers'),
  get: (slot) => fetchJSON(`/api/chats/providers/${encodeURIComponent(slot)}`),
  set: (slot, provider) => fetchJSON(`/api/chats/providers/${encodeURIComponent(slot)}`, { method: 'PUT', body: JSON.stringify({ provider }) }),
}

// The notification center: updates, finished operations and what ended while the
// user was elsewhere. It does not depend on the chats, so the paths are its own.
export const chatNotificationsApi = {
  list: (unread, limit = 50) => fetchJSON(`/api/notifications${q({ unread: unread ? 1 : undefined, limit })}`),
  read: (body) => postJSON('/api/notifications/read', body),
  remove: (ids) => fetchJSON('/api/notifications', { method: 'DELETE', body: JSON.stringify({ ids }) }),
  // Every notification of the user, or with readOnly only the read ones.
  clear: (readOnly) => fetchJSON('/api/notifications', { method: 'DELETE', body: JSON.stringify({ all: true, read_only: readOnly || undefined }) }),
  eventsUrl: () => apiUrl('/api/notifications/events'),
}

// What the conversion of the old chat, agents and skills did, for the viewer.
export const chatConversionApi = {
  get: () => fetchJSON('/api/chats/conversion'),
}

// Browser push for the inbox.
export const chatPushApi = {
  key: () => fetchJSON('/api/notifications/push/key'),
  subscribe: (subscription) => postJSON('/api/notifications/push/subscribe', subscription),
  unsubscribe: (endpoint) => fetchJSON('/api/notifications/push/subscribe', { method: 'DELETE', body: JSON.stringify({ endpoint }) }),
}

// Resources API
export const resourcesApi = {
  get: () => fetchJSON(API_CONFIG.endpoints.resources),
  // This host's readings over a window, and day by day (admin; see nodeTelemetry.js).
  history: (window) => fetchJSON(localHistoryPath(window)),
  daily: (days) => fetchJSON(localDailyPath(days)),
}

// Operations API
export const operationsApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.operations),
  cancel: (jobID) => postJSON(API_CONFIG.endpoints.cancelOperation(jobID), {}),
  pause: (jobID) => postJSON(API_CONFIG.endpoints.pauseOperation(jobID), {}),
  resume: (jobID) => postJSON(API_CONFIG.endpoints.resumeOperation(jobID), {}),
  dismiss: (jobID) => postJSON(API_CONFIG.endpoints.dismissOperation(jobID), {}),
  // Replays the request stored with a failed model install; 404 when none is.
  retry: (jobID) => postJSON(API_CONFIG.endpoints.retryOperation(jobID), {}),
  history: () => fetchJSON(API_CONFIG.endpoints.operationsHistory),
}

// The one previous version the server keeps of each backend and model (admin),
// and the roll back to it. rollBack answers { jobID, kind, name }; a 409 says
// in err.body.code why it cannot work now.
export const previousVersionsApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.previousVersions),
  rollBack: (kind, name) => postJSON(API_CONFIG.endpoints.rollBack(kind, name), {}),
  remove: (kind, name) => fetchJSON(API_CONFIG.endpoints.previousVersion(kind, name), { method: 'DELETE' }),
  removeAll: () => fetchJSON(API_CONFIG.endpoints.previousVersions, { method: 'DELETE' }),
  releaseBackendHold: (name) => postJSON(API_CONFIG.endpoints.releaseBackendHold(name), {}),
}

// Settings API
export const settingsApi = {
  get: () => fetchJSON(API_CONFIG.endpoints.settings),
  save: (body) => postJSON(API_CONFIG.endpoints.settings, body),
}

// Storage reclaim (admin).
//   status()                  -> { categories: [...], recent_events: [...] }
//   reclaim(category, dryRun) -> the plan; only dryRun false deletes
export const storageApi = {
  status: () => fetchJSON(API_CONFIG.endpoints.storage),
  reclaim: (category, dryRun) => postJSON(API_CONFIG.endpoints.storageReclaim, { category, dry_run: dryRun }),
  // Dry runs of the models: the state of each one, and the plan for an install.
  modelStates: () => postJSON(API_CONFIG.endpoints.storageReclaim, { category: 'models', dry_run: true, include_items: true }),
  installPlan: (bytes) => postJSON(API_CONFIG.endpoints.storageReclaim, { category: 'models', dry_run: true, incoming_bytes: bytes }),
}

// The disk prompt cache of llama.cpp.
//   status()        -> { enabled, shared, nodes: [{ node, bytes, files, namespaces, status, models }] }  (admin)
//   clear(model)    -> { files, bytes }   one model, or every model when model is empty (admin)
//   clearMine()     -> { files, bytes }   the cached prompts of the caller
export const promptCacheApi = {
  status: () => fetchJSON(API_CONFIG.endpoints.promptCache),
  clear: (model) => postJSON(API_CONFIG.endpoints.promptCacheClear, model ? { model } : {}),
  clearMine: () => fetchJSON(API_CONFIG.endpoints.promptCacheMine, { method: 'DELETE' }),
  // One run of the disk space reclaimer. A dry run lists what it would delete.
  reclaim: (dryRun = true) => postJSON(API_CONFIG.endpoints.promptCacheReclaim, { dry_run: dryRun }),
}

// P2P relays and identity (the P2P settings page). Status, invites and devices
// are in their own block.
export const p2pRelaysApi = {
  status: () => fetchJSON(API_CONFIG.endpoints.p2pStatus),
  list: () => fetchJSON(API_CONFIG.endpoints.p2pRelays),
  add: (addr, label = '', claimCode = '') => postJSON(API_CONFIG.endpoints.p2pRelays, { addr, label, ...(claimCode ? { claim_code: claimCode } : {}) }),
  remove: (id) => fetchJSON(API_CONFIG.endpoints.p2pRelay(id), { method: 'DELETE' }),
  check: (id) => postJSON(API_CONFIG.endpoints.p2pRelayCheck(id), {}),
  sync: (id) => postJSON(API_CONFIG.endpoints.p2pRelaySync(id), {}),
  claim: (id, code) => postJSON(API_CONFIG.endpoints.p2pRelayClaim(id), { code }),
  limits: (id) => fetchJSON(API_CONFIG.endpoints.p2pRelayLimits(id)),
  setLimits: (id, body) => fetchJSON(API_CONFIG.endpoints.p2pRelayLimits(id), { method: 'PUT', body: JSON.stringify(body) }),
  regenerateIdentity: () => postJSON(API_CONFIG.endpoints.p2pIdentityRegenerate, { confirm: true }),
}

// Branding / whitelabeling
// /api/branding is public (no auth) — the login page reads it before the
// user signs in. Asset uploads/deletes still require admin privileges.
export const brandingApi = {
  get: () => fetchJSON('/api/branding'),
  uploadAsset: (kind, file) => {
    const fd = new FormData()
    fd.append('file', file)
    return fetch(apiUrl(`/api/branding/asset/${enc(kind)}`), {
      method: 'POST',
      body: fd,
      credentials: 'include',
    }).then(handleResponse)
  },
  deleteAsset: (kind) => fetch(apiUrl(`/api/branding/asset/${enc(kind)}`), {
    method: 'DELETE',
    credentials: 'include',
  }).then(handleResponse),
}

// Backend Logs API
const withRun = (path, run) => (run ? `${path}?run=${encodeURIComponent(run)}` : path)
export const backendLogsApi = {
  listModels: () => fetchJSON(API_CONFIG.endpoints.backendLogs),
  // `run` is the ID of one process (backendRunsApi): only its lines.
  getLines: (modelId, run) => fetchJSON(withRun(API_CONFIG.endpoints.backendLogsModel(modelId), run)),
  clear: (modelId) => postJSON(API_CONFIG.endpoints.clearBackendLogs(modelId), {}),
}

// The processes of the backends and how they ended:
//   { runs, workers, storage }
export const backendRunsApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.backendRuns),
  dismiss: ({ id, node_id }) => postJSON(API_CONFIG.endpoints.dismissBackendRun, { id, node_id: node_id || '' }),
}

// How the last load of each model ended. `endedAt` must be the ended_at of the
// list, as it came: the server compares it with the failure it holds.
export const loadOutcomesApi = {
  list: async () => (await fetchJSON(API_CONFIG.endpoints.loadOutcomes))?.outcomes || [],
  dismiss: ({ model, node_id, ended_at }) => postJSON(API_CONFIG.endpoints.dismissLoadOutcome, { model, node_id: node_id || '', ended_at }),
}

// Traces API
//
// The list endpoints return a bounded page with the heavy request/response
// bodies stripped; the total buffered count arrives in X-Total-Count and the
// full record is fetched per trace when a row is expanded. Polling the
// unbounded form used to move tens of megabytes every few seconds.
export const DEFAULT_TRACE_PAGE_SIZE = 50

async function fetchTracePage(endpoint, { limit = DEFAULT_TRACE_PAGE_SIZE, offset = 0, full = false } = {}) {
  const response = await fetch(buildUrl(endpoint, { limit, offset, full: full ? 'true' : undefined }), {
    headers: { 'Content-Type': 'application/json' },
  })
  const items = await handleResponse(response)
  const list = Array.isArray(items) ? items : []
  const total = parseInt(response.headers.get('X-Total-Count') || '', 10)
  return { items: list, total: Number.isNaN(total) ? list.length : total }
}

export const tracesApi = {
  get: (opts) => fetchTracePage(API_CONFIG.endpoints.traces, opts),
  // Counted totals, so a dashboard does not fetch the whole list to size it.
  // `hours` picks the window the server counts over (1 to 168).
  summary: (hours) => fetchJSON(hours ? `${API_CONFIG.endpoints.tracesSummary}?hours=${hours}` : API_CONFIG.endpoints.tracesSummary),
  getOne: (id) => fetchJSON(API_CONFIG.endpoints.trace(id)),
  clear: () => postJSON(API_CONFIG.endpoints.clearTraces, {}),
  getBackend: (opts) => fetchTracePage(API_CONFIG.endpoints.backendTraces, opts),
  getBackendOne: (id) => fetchJSON(API_CONFIG.endpoints.backendTrace(id)),
  clearBackend: () => postJSON(API_CONFIG.endpoints.clearBackendTraces, {}),
}

// Prometheus exposition text from /metrics (admin only). Returns the status and
// the text, so a page can tell a route that is off (404) from one that refused
// the caller (401, 403) and from a network failure (status 0).
export const metricsApi = {
  scrape: async () => {
    try {
      const response = await fetch(apiUrl('/metrics'))
      return { status: response.status, text: response.ok ? await response.text() : '' }
    } catch {
      return { status: 0, text: '' }
    }
  },
}

// P2P layer: status, invites and paired devices (admin). Invites and devices
// answer 409 outside mode "share". The invite link is in the mint answer only.
export const p2pNetApi = {
  lan: (signal) => fetchJSON(API_CONFIG.endpoints.p2pLan, { signal, cache: 'no-store' }),
  decideLan: (peerId, sessionId, approve) => postJSON(API_CONFIG.endpoints.p2pLanDecision, {
    peer_id: peerId, session_id: sessionId, approve,
  }),
  status: () => fetchJSON(API_CONFIG.endpoints.p2pStatus),
  mintInvite: (body) => postJSON(API_CONFIG.endpoints.p2pInvites, body),
  invites: () => fetchJSON(API_CONFIG.endpoints.p2pInvites),
  cancelInvite: (id) => fetchJSON(API_CONFIG.endpoints.p2pInvite(id), { method: 'DELETE' }),
  devices: () => fetchJSON(API_CONFIG.endpoints.p2pDevices),
  revokeDevice: (id) => fetchJSON(API_CONFIG.endpoints.p2pDevice(id), { method: 'DELETE' }),
  // The policy of the invites users mint for their own devices (admin).
  userPairing: () => fetchJSON(API_CONFIG.endpoints.p2pUserPairing),
  setUserPairing: (patch) => fetchJSON(API_CONFIG.endpoints.p2pUserPairing, { method: 'PUT', body: JSON.stringify(patch) }),
}

// The sharing center: what this instance shares with its paired peers (folders,
// collections, agents, lent workers) and what they share with it. The owner side
// lists, creates, changes and revokes shares; the client side reads the catalogs
// of the peers, mounts folders and collections in Files (read them with
// ?remote=<peer>:<share>), and borrows lent workers.
export const p2pSharesApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.p2pShares),
  create: (body) => postJSON(API_CONFIG.endpoints.p2pShares, body),
  update: (id, patch) => fetchJSON(API_CONFIG.endpoints.p2pShare(id), { method: 'PATCH', body: JSON.stringify(patch) }),
  revoke: (id) => fetchJSON(API_CONFIG.endpoints.p2pShare(id), { method: 'DELETE' }),
  resources: (kind) => fetchJSON(`${API_CONFIG.endpoints.p2pSharesResources}?kind=${encodeURIComponent(kind)}`),
  sharedWithMe: () => fetchJSON(API_CONFIG.endpoints.p2pSharedWithMe, { cache: 'no-store' }),
  mount: (peer, share) => postJSON(API_CONFIG.endpoints.p2pSharesMounts, { peer, share }),
  unmount: (peer, share) => fetchJSON(API_CONFIG.endpoints.p2pSharesMount(peer, share), { method: 'DELETE' }),
  clearCache: (peer, share) => fetchJSON(API_CONFIG.endpoints.p2pSharesCache(peer, share), { method: 'DELETE' }),
  leases: () => fetchJSON(API_CONFIG.endpoints.p2pLeases),
  decideLease: (id, decision, caps) => postJSON(API_CONFIG.endpoints.p2pLease(id), { decision, ...(caps ? { caps } : {}) }),
  borrow: (peer, share) => postJSON(API_CONFIG.endpoints.p2pBorrow, { peer, share }),
  unborrow: (peer, share) => fetchJSON(API_CONFIG.endpoints.p2pUnborrow(peer, share), { method: 'DELETE' }),
}

// Agents shared over P2P. The shares are the owner's admin side; the remote
// agents are what paired peers share with this instance (feature p2p_pair).
// A chat with one goes through the local proxy (utils/remoteAgents.js).
export const p2pAgentsApi = {
  shares: () => fetchJSON(API_CONFIG.endpoints.p2pAgentShares),
  share: (body) => postJSON(API_CONFIG.endpoints.p2pAgentShares, body),
  unshare: (id) => fetchJSON(API_CONFIG.endpoints.p2pAgentShare(id), { method: 'DELETE' }),
  remote: () => fetchJSON(API_CONFIG.endpoints.p2pRemoteAgents),
}

// A signed-in user's own devices (feature p2p_pair). A device paired from
// here signs in as the user. 409 needs_account without a user account, 429
// limit_reached at a limit, 400 for a life over the cap.
export const myP2PApi = {
  me: () => fetchJSON(API_CONFIG.endpoints.p2pMe),
  mintInvite: (label, ttlSeconds, allowOpenRelay) => postJSON(API_CONFIG.endpoints.p2pMyInvites, { label, ttl_seconds: ttlSeconds, allow_open_relay: allowOpenRelay }),
  invites: () => fetchJSON(API_CONFIG.endpoints.p2pMyInvites),
  cancelInvite: (id) => fetchJSON(API_CONFIG.endpoints.p2pMyInvite(id), { method: 'DELETE' }),
  devices: () => fetchJSON(API_CONFIG.endpoints.p2pMyDevices),
  renameDevice: (id, label) => fetchJSON(API_CONFIG.endpoints.p2pMyDevice(id), { method: 'PATCH', body: JSON.stringify({ label }) }),
  revokeDevice: (id) => fetchJSON(API_CONFIG.endpoints.p2pMyDevice(id), { method: 'DELETE' }),
}

// Sharing groups (admin): named sets of paired peers and local accounts to
// which remotes and federation groups are shared. Not federation groups.
export const p2pGroupsApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.p2pGroups),
  matrix: () => fetchJSON(API_CONFIG.endpoints.p2pGroupMatrix),
  create: (body) => postJSON(API_CONFIG.endpoints.p2pGroups, body),
  update: (id, body) => fetchJSON(API_CONFIG.endpoints.p2pGroup(id), { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (id) => fetchJSON(API_CONFIG.endpoints.p2pGroup(id), { method: 'DELETE' }),
  assign: (id, kind, rid) => postJSON(API_CONFIG.endpoints.p2pGroupShares(id), { kind, id: rid }),
  unassign: (id, kind, rid) => fetchJSON(`${API_CONFIG.endpoints.p2pGroupShares(id)}?kind=${encodeURIComponent(kind)}&rid=${encodeURIComponent(rid)}`, { method: 'DELETE' }),
}

// Federation (admin): the instances that can serve a group and the groups,
// each one model name served by several instances.
export const federationApi = {
  get: () => fetchJSON(API_CONFIG.endpoints.federation),
  create: (body) => postJSON(API_CONFIG.endpoints.federationGroups, body),
  update: (name, body) => fetchJSON(API_CONFIG.endpoints.federationGroup(name), { method: 'PATCH', body: JSON.stringify(body) }),
  remove: (name) => fetchJSON(API_CONFIG.endpoints.federationGroup(name), { method: 'DELETE' }),
  drain: (name, model, drain) => postJSON(API_CONFIG.endpoints.federationDrain(name), { model, drain }),
}

// Model-split workers: llama.cpp RPC and MLX workers that lend their memory to
// models on this server, or on the cluster node each is attached to. Answers
// 409 outside mode "share".
export const p2pSplitApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.p2pSplitWorkers),
  setSlowPath: (id, allow) => fetchJSON(API_CONFIG.endpoints.p2pSplitWorker(id), { method: 'PATCH', body: JSON.stringify({ allow_slow_path: allow }) }),
  // nodeId '' attaches the worker to this instance.
  setNode: (id, nodeId) => fetchJSON(API_CONFIG.endpoints.p2pSplitWorker(id), { method: 'PATCH', body: JSON.stringify({ node_id: nodeId }) }),
}

// Image generation
export const imageApi = {
  upscale: async ({ model, image, scale }) => {
    const form = new FormData()
    form.append('model', model)
    form.append('image', image)
    form.append('scale', String(scale))
    return handleResponse(await fetch(apiUrl('/v1/images/upscale'), { method: 'POST', body: form }))
  },
  generate: (body) => postJSON(API_CONFIG.endpoints.imageGenerations, body),
}

// Video generation
export const videoApi = {
  generate: (body) => postJSON(API_CONFIG.endpoints.video, body),
}

export const threeDApi = {
  animate: (body) => postJSON(API_CONFIG.endpoints.threeDAnimate, body),
  generate: (body) => postJSON(API_CONFIG.endpoints.threeDGenerations, body),
  remesh: async (mesh, model, detail) => {
    const form = new FormData()
    form.append('model', model)
    form.append('detail', String(detail))
    form.append('mesh', mesh, 'source.glb')
    const response = await fetch(apiUrl(API_CONFIG.endpoints.threeDRemesh), {
      method: 'POST',
      body: form,
    })
    await handleResponse(response)
    return response.blob()
  },
}

// parseAudioBlobResponse — shared response handling for audio-blob endpoints.
// Throws on non-2xx (with the API error message when present); returns the
// blob plus the parsed Content-Disposition filename mapped to the server's
// /generated-audio/ path so the UI can persist it in history. The audio
// transform endpoint also surfaces the persisted *input* paths via
// X-Audio-Input-Url / X-Audio-Reference-Url headers so the UI can replay
// past (input, reference, output) triples from history.
async function parseAudioBlobResponse(response) {
  if (!response.ok) {
    const data = await response.json().catch(() => ({}))
    throw new Error(data?.error?.message || `HTTP ${response.status}`)
  }
  let serverUrl = null
  const disposition = response.headers.get('content-disposition')
  if (disposition) {
    const match = disposition.match(/filename[^;=\n]*=["']?([^"';\n]*)["']?/)
    if (match && match[1]) serverUrl = '/generated-audio/' + match[1]
  }
  const inputUrl = response.headers.get('x-audio-input-url') || null
  const referenceUrl = response.headers.get('x-audio-reference-url') || null
  const blob = await response.blob()
  return { blob, serverUrl, inputUrl, referenceUrl }
}

async function postAudioBlob(endpoint, body, signal) {
  const response = await fetch(apiUrl(endpoint), {
    method: 'POST',
    headers: incognitoHeaders({ 'Content-Type': 'application/json' }),
    body: JSON.stringify(body),
    ...(signal ? { signal } : {}),
  })
  return parseAudioBlobResponse(response)
}

async function postMultipartAudioBlob(endpoint, formData) {
  const response = await fetch(apiUrl(endpoint), { method: 'POST', body: formData })
  return parseAudioBlobResponse(response)
}

// Ends an incognito chat of this tab on the server and forgets it. keepalive
// lets the request finish while the tab closes. A chat that is not one of the
// tab's incognito chats is left alone: this never deletes a kept chat.
export function discardIncognitoChat(id, { keepalive = false } = {}) {
  const level = incognitoChatLevel(id)
  if (!level) return
  forgetIncognitoChat(id)
  fetch(apiUrl(API_CONFIG.endpoints.chat(id)), { method: 'DELETE', keepalive, headers: { [INCOGNITO_HEADER]: level } }).catch(() => {})
}

// TTS
export const ttsApi = {
  generate: (body) => postAudioBlob(API_CONFIG.endpoints.tts, body),
  generateV1: (body) => postAudioBlob(API_CONFIG.endpoints.audioSpeech, body),
}

// Live voice mode: one reply chunk as a WAV blob.
export const liveApi = {
  speak: (model, text, signal) => postAudioBlob(
    API_CONFIG.endpoints.audioSpeech,
    { model, input: text, response_format: 'wav', stream: false },
    signal,
  ).then(({ blob }) => blob),
}

// Reusable voice-cloning profiles. The browser uploads multipart PCM-WAV;
// list/preview are available to TTS-authorized users while mutations are
// enforced as admin-only by the server.
export const voiceProfilesApi = {
  list: () => fetchJSON('/api/voice-profiles'),
  create: (formData) => fetch(apiUrl('/api/voice-profiles'), {
    method: 'POST',
    body: formData,
  }).then(handleResponse),
  delete: (id) => fetch(apiUrl(`/api/voice-profiles/${enc(id)}`), {
    method: 'DELETE',
  }).then(handleResponse),
  audioUrl: (id) => apiUrl(`/api/voice-profiles/${enc(id)}/audio`),
}

// Sound generation
export const soundApi = {
  generate: (body) => postAudioBlob(API_CONFIG.endpoints.soundGeneration, body),
}

// Audio transform (echo cancellation, noise suppression, voice conversion, etc.)
export const audioTransformApi = {
  process: ({ model, audioFile, referenceFile, format, sampleRate, params }) => {
    const fd = new FormData()
    fd.append('model', model)
    fd.append('audio', audioFile, audioFile?.name || 'audio.wav')
    if (referenceFile) fd.append('reference', referenceFile, referenceFile.name || 'reference.wav')
    if (format) fd.append('response_format', format)
    if (sampleRate) fd.append('sample_rate', String(sampleRate))
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        if (v == null || v === '') continue
        fd.append(`params[${k}]`, String(v))
      }
    }
    return postMultipartAudioBlob(API_CONFIG.endpoints.audioTransformations, fd)
  },
  streamUrl: () => apiUrl(API_CONFIG.endpoints.audioTransformStream).replace(/^http/, 'ws'),
}

// Audio transcription
export const audioApi = {
  transcribe: async (formData, signal) => {
    const response = await fetch(apiUrl(API_CONFIG.endpoints.audioTranscriptions), {
      method: 'POST',
      body: formData,
      signal,
      headers: incognitoHeaders(),
    })
    return handleResponse(response)
  },
}

// Face biometrics — backend spec: core/http/endpoints/localai/face_*.go
export const faceApi = {
  verify: (body) => postJSON(API_CONFIG.endpoints.faceVerify, body),
  analyze: (body) => postJSON(API_CONFIG.endpoints.faceAnalyze, body),
  embed: (body) => postJSON(API_CONFIG.endpoints.faceEmbed, body),
  register: (body) => postJSON(API_CONFIG.endpoints.faceRegister, body),
  identify: (body) => postJSON(API_CONFIG.endpoints.faceIdentify, body),
  forget: (body) => postJSON(API_CONFIG.endpoints.faceForget, body),
}

// Voice biometrics — backend spec: core/http/endpoints/localai/voice_*.go
export const voiceApi = {
  verify: (body) => postJSON(API_CONFIG.endpoints.voiceVerify, body),
  analyze: (body) => postJSON(API_CONFIG.endpoints.voiceAnalyze, body),
  embed: (body) => postJSON(API_CONFIG.endpoints.voiceEmbed, body),
  register: (body) => postJSON(API_CONFIG.endpoints.voiceRegister, body),
  identify: (body) => postJSON(API_CONFIG.endpoints.voiceIdentify, body),
  forget: (body) => postJSON(API_CONFIG.endpoints.voiceForget, body),
}

// Realtime / WebRTC
export const realtimeApi = {
  call: (body) => postJSON(API_CONFIG.endpoints.realtimeCalls, body),
  pipelineModels: () => fetchJSON(API_CONFIG.endpoints.pipelineModels),
}

// Backend control
export const backendControlApi = {
  shutdown: (body) => postJSON(API_CONFIG.endpoints.backendShutdown, body),
  // Pre-load a model (or all of a realtime pipeline's sub-models) into memory.
  // body: { model: "<name>" }. Inverse of shutdown.
  load: (body) => postJSON(API_CONFIG.endpoints.backendLoad, body),
}

// System info
export const systemApi = {
  version: () => fetchJSON(API_CONFIG.endpoints.version),
  info: () => fetchJSON(API_CONFIG.endpoints.system),
}

export const agentCollectionsApi = {
  list: (allUsers) => fetchJSON(`/api/collections${allUsers ? '?all_users=true' : ''}`),
  create: (name) => postJSON('/api/collections', { name }),
  upload: (name, formData, userId) => fetch(apiUrl(`/api/collections/${enc(name)}/upload${userQ(userId)}`), { method: 'POST', body: formData }).then(handleResponse),
  entries: (name, userId) => fetchJSON(`/api/collections/${enc(name)}/entries${userQ(userId)}`),
  entryContent: (name, entry, userId) => fetchJSON(`/api/collections/${enc(name)}/entries/${encodeURIComponent(entry)}${userQ(userId)}`),
  search: (name, query, maxResults, userId) => postJSON(`/api/collections/${enc(name)}/search${userQ(userId)}`, { query, max_results: maxResults }),
  reset: (name, userId) => postJSON(`/api/collections/${enc(name)}/reset${userQ(userId)}`),
  remove: (name, userId) => fetchJSON(`/api/collections/${enc(name)}${userQ(userId)}`, { method: 'DELETE' }),
  deleteEntry: (name, entry, userId) => fetchJSON(`/api/collections/${enc(name)}/entry/delete${userQ(userId)}`, { method: 'DELETE', body: JSON.stringify({ entry }), headers: { 'Content-Type': 'application/json' } }),
  sources: (name, userId) => fetchJSON(`/api/collections/${enc(name)}/sources${userQ(userId)}`),
  addSource: (name, url, interval, userId) => postJSON(`/api/collections/${enc(name)}/sources${userQ(userId)}`, {
    url,
    update_interval: interval === undefined ? undefined : Number(interval),
  }),
  removeSource: (name, url, userId) => fetchJSON(`/api/collections/${enc(name)}/sources${userQ(userId)}`, { method: 'DELETE', body: JSON.stringify({ url }), headers: { 'Content-Type': 'application/json' } }),
  // Makes a collection of the caller shareable: { resource_id, shared_with },
  // the ID of the collection in /api/shares/collection (sharesApi).
  share: (name) => postJSON(`/api/collections/${enc(name)}/share`, {}),
}

// Usage API
export const usageApi = {
  getMyUsage: (period) => fetchJSON(`/api/auth/usage?period=${period || 'month'}`),
  getAdminUsage: (period, userId) => {
    let url = `/api/auth/admin/usage?period=${period || 'month'}`
    if (userId) url += `&user_id=${encodeURIComponent(userId)}`
    return fetchJSON(url)
  },
  getMySources: (period) =>
    fetchJSON(`/api/auth/usage/sources?period=${period || 'month'}`),
  getAdminSources: (period, userId, apiKeyId) => {
    let url = `/api/auth/admin/usage/sources?period=${period || 'month'}`
    if (userId) url += `&user_id=${encodeURIComponent(userId)}`
    if (apiKeyId) url += `&api_key_id=${encodeURIComponent(apiKeyId)}`
    return fetchJSON(url)
  },
  getMyQuotas: () => fetchJSON('/api/auth/quota'),
}

// Admin Users API
export const adminUsersApi = {
  list: () => fetchJSON('/api/auth/admin/users'),
  getLimit: () => fetchJSON('/api/auth/user-limit'),
  setRole: (id, role) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/role`, {
    method: 'PUT', body: JSON.stringify({ role }), headers: { 'Content-Type': 'application/json' },
  }),
  delete: (id) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  setStatus: (id, status) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/status`, {
    method: 'PUT', body: JSON.stringify({ status }), headers: { 'Content-Type': 'application/json' },
  }),
  getPermissions: (id) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/permissions`),
  setPermissions: (id, perms) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/permissions`, {
    method: 'PUT', body: JSON.stringify(perms), headers: { 'Content-Type': 'application/json' },
  }),
  getFeatures: () => fetchJSON('/api/auth/admin/features'),
  // Only a feature whose meta says configurable accepts a default.
  setFeatureDefault: (feature, enabled) => fetchJSON(`/api/auth/admin/features/${encodeURIComponent(feature)}/default`, {
    method: 'PUT', body: JSON.stringify({ enabled }), headers: { 'Content-Type': 'application/json' },
  }),
  setModels: (id, allowlist) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/models`, {
    method: 'PUT', body: JSON.stringify(allowlist), headers: { 'Content-Type': 'application/json' },
  }),
  // The answer may carry `warning`: the access is saved, but taking away what
  // it removed did not finish.
  setAddons: (id, allowlist) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/addons`, {
    method: 'PUT', body: JSON.stringify(allowlist), headers: { 'Content-Type': 'application/json' },
  }),
  getQuotas: (id) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/quotas`),
  setQuota: (id, quota) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/quotas`, {
    method: 'PUT', body: JSON.stringify(quota), headers: { 'Content-Type': 'application/json' },
  }),
  deleteQuota: (id, quotaId) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/quotas/${encodeURIComponent(quotaId)}`, {
    method: 'DELETE',
  }),
  resetPassword: (id, password, acknowledgeWeak = false) => fetchJSON(`/api/auth/admin/users/${encodeURIComponent(id)}/password`, {
    method: 'PUT',
    body: JSON.stringify({ password, acknowledge_weak_password: acknowledgeWeak }),
    headers: { 'Content-Type': 'application/json' },
  }),
}

// Profile API
export const profileApi = {
  get: () => fetchJSON('/api/auth/me'),
  updateName: (name) => fetchJSON('/api/auth/profile', {
    method: 'PUT', body: JSON.stringify({ name }), headers: { 'Content-Type': 'application/json' },
  }),
  updateProfile: (name, avatarUrl) => fetchJSON('/api/auth/profile', {
    method: 'PUT', body: JSON.stringify({ name, avatar_url: avatarUrl || '' }), headers: { 'Content-Type': 'application/json' },
  }),
  changePassword: (currentPassword, newPassword, acknowledgeWeak = false) => fetchJSON('/api/auth/password', {
    method: 'PUT',
    body: JSON.stringify({ current_password: currentPassword, new_password: newPassword, acknowledge_weak_password: acknowledgeWeak }),
    headers: { 'Content-Type': 'application/json' },
  }),
}

// Admin Invites API
export const adminInvitesApi = {
  list: () => fetchJSON('/api/auth/admin/invites'),
  create: (expiresInHours = 168) => postJSON('/api/auth/admin/invites', { expiresInHours }),
  delete: (id) => fetchJSON(`/api/auth/admin/invites/${encodeURIComponent(id)}`, { method: 'DELETE' }),
}

// API Keys
export const apiKeysApi = {
  list: () => fetchJSON('/api/auth/api-keys'),
  // expiresIn is "30d", "90d" or "1y"; without it the server applies its own default.
  create: (name, expiresIn) => postJSON('/api/auth/api-keys', expiresIn ? { name, expiresIn } : { name }),
  revoke: (id, options) => fetchJSON(`/api/auth/api-keys/${encodeURIComponent(id)}`, { ...options, method: 'DELETE' }),
  // pausedUntil is an RFC3339 string or null; disabled pauses until resumed.
  setPause: (id, disabled, pausedUntil = null) => fetchJSON(`/api/auth/api-keys/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ disabled, paused_until: pausedUntil }),
  }),
}

// Fine-tuning API
export const fineTuneApi = {
  listBackends: () => fetchJSON('/api/fine-tuning/backends'),
  startJob: (data) => postJSON('/api/fine-tuning/jobs', data),
  listJobs: () => fetchJSON('/api/fine-tuning/jobs'),
  getJob: (id) => fetchJSON(`/api/fine-tuning/jobs/${enc(id)}`),
  stopJob: (id, saveCheckpoint) => fetchJSON(`/api/fine-tuning/jobs/${enc(id)}/stop?save_checkpoint=${saveCheckpoint ? 'true' : 'false'}`, { method: 'POST' }),
  deleteJob: (id) => fetchJSON(`/api/fine-tuning/jobs/${enc(id)}`, { method: 'DELETE' }),
  listCheckpoints: (id) => fetchJSON(`/api/fine-tuning/jobs/${enc(id)}/checkpoints`),
  exportModel: (id, data) => postJSON(`/api/fine-tuning/jobs/${enc(id)}/export`, data),
  uploadDataset: (file) => {
    const formData = new FormData()
    formData.append('file', file)
    return fetch(apiUrl('/api/fine-tuning/datasets'), { method: 'POST', body: formData }).then(handleResponse)
  },
  progressUrl: (id) => apiUrl(`/api/fine-tuning/jobs/${enc(id)}/progress`),
  downloadUrl: (id) => apiUrl(`/api/fine-tuning/jobs/${enc(id)}/download`),
}

// Quantization API
export const quantizationApi = {
  listBackends: () => fetchJSON('/api/quantization/backends'),
  startJob: (data) => postJSON('/api/quantization/jobs', data),
  listJobs: () => fetchJSON('/api/quantization/jobs'),
  getJob: (id) => fetchJSON(`/api/quantization/jobs/${enc(id)}`),
  stopJob: (id) => fetchJSON(`/api/quantization/jobs/${enc(id)}/stop`, { method: 'POST' }),
  deleteJob: (id) => fetchJSON(`/api/quantization/jobs/${enc(id)}`, { method: 'DELETE' }),
  importModel: (id, data) => postJSON(`/api/quantization/jobs/${enc(id)}/import`, data),
  progressUrl: (id) => apiUrl(`/api/quantization/jobs/${enc(id)}/progress`),
  downloadUrl: (id) => apiUrl(`/api/quantization/jobs/${enc(id)}/download`),
}

// Failover chains API. Health is pushed over /api/failover/events (SSE);
// list() seeds the view and backs the periodic resync.
export const failoverApi = {
  list: () => fetchJSON(API_CONFIG.endpoints.failoverChains),
  get: (name) => fetchJSON(API_CONFIG.endpoints.failoverChain(name)),
  pin: (name, target) => postJSON(API_CONFIG.endpoints.failoverPin(name), { target }),
  unpin: (name) => fetchJSON(API_CONFIG.endpoints.failoverPin(name), { method: 'DELETE' }),
  eventsUrl: () => API_CONFIG.endpoints.failoverEvents,
}

// Nodes API (distributed)
// Admin API of the cluster settings. A read also carries the broadcast bus of
// the frontend that answers and the live frontends.
export const clusterApi = {
  settings: () => fetchJSON(API_CONFIG.endpoints.clusterSettings),
  saveSettings: (settings) => fetchJSON(API_CONFIG.endpoints.clusterSettings, {
    method: 'PUT',
    body: JSON.stringify(settings),
  }),
  // Join tokens: mint one (the answer holds the plain token and the commands,
  // once), list them, revoke one. Admin only; 503 on a frontend that is not
  // distributed.
  mintJoinToken: (body) => postJSON(API_CONFIG.endpoints.clusterJoinTokens, body),
  joinTokens: () => fetchJSON(API_CONFIG.endpoints.clusterJoinTokens),
  revokeJoinToken: (id) => fetchJSON(API_CONFIG.endpoints.clusterJoinToken(id), { method: 'DELETE' }),
}

// This instance joining another one as a worker through a share link. Admin
// only. The link is a credential: it travels in the body of a request and
// nowhere else.
//   status()          -> { state, url?, name?, node_name?, offer?, last_error?, since }; 503: cannot join
//   preview(link)     -> { host, machine, offer }
//   join(body)        -> status; body: { link, node_name, offer }
//   saveOffer(offer)  -> status; 404 when not joined
//   leave()           -> status ("left"); 404 when not joined
export const instanceJoinApi = {
  status: () => fetchJSON(API_CONFIG.endpoints.instanceJoin),
  preview: (link) => postJSON(API_CONFIG.endpoints.instanceJoinPreview, { link }),
  join: (body) => postJSON(API_CONFIG.endpoints.instanceJoin, body),
  saveOffer: (offer) => fetchJSON(API_CONFIG.endpoints.instanceJoinOffer, { method: 'PUT', body: JSON.stringify(offer) }),
  leave: () => fetchJSON(API_CONFIG.endpoints.instanceJoin, { method: 'DELETE' }),
}

export const nodesApi = {
  // The storage reclaim of one worker. A field set to null removes its
  // override; dry_run false deletes.
  storage: (id) => fetchJSON(API_CONFIG.endpoints.nodeReclaim(id)),
  setStorage: (id, body) => fetchJSON(API_CONFIG.endpoints.nodeReclaimSettings(id), { method: 'PUT', body: JSON.stringify(body) }),
  clearStorage: (id, category) => fetchJSON(`${API_CONFIG.endpoints.nodeReclaimSettings(id)}?category=${enc(category)}`, { method: 'DELETE' }),
  runStorage: (id, category, dryRun) => postJSON(API_CONFIG.endpoints.nodeReclaimRun(id), { category, dry_run: dryRun }),
  list: () => fetchJSON(API_CONFIG.endpoints.nodes),
  get: (id) => fetchJSON(API_CONFIG.endpoints.node(id)),
  delete: (id) => fetchJSON(API_CONFIG.endpoints.node(id), { method: 'DELETE' }),
  drain: (id) => postJSON(API_CONFIG.endpoints.nodeDrain(id), {}),
  resume: (id) => postJSON(API_CONFIG.endpoints.nodeResume(id), {}),
  approve: (id) => postJSON(API_CONFIG.endpoints.nodeApprove(id), {}),
  getModels: (id) => fetchJSON(API_CONFIG.endpoints.nodeModels(id)),
  // The loaded replicas of every healthy worker, in one call.
  allModels: () => fetchJSON(API_CONFIG.endpoints.nodesModels),
  // One worker's readings over a window, and day by day (optional telemetry, see nodeTelemetry.js).
  history: (id, window) => fetchJSON(nodeHistoryPath(id, window)),
  daily: (id, days) => fetchJSON(nodeDailyPath(id, days)),
  dailyAll: (days) => fetchJSON(nodesDailyPath(days)),
  historyAll: () => fetchJSON(NODES_HISTORY_PATH),
  // The fleet totals of the readings (admin).
  summary: () => fetchJSON('/api/nodes/summary'),
  getBackends: (id) => fetchJSON(API_CONFIG.endpoints.nodeBackends(id)),
  // installBackend installs a gallery backend on a single node. opts can
  // override the gallery path and supply a direct URI (OCI image / URL / file
  // path) plus an optional name+alias, mirroring the standalone /backends/
  // install-external surface but scoped to one node.
  installBackend: (id, backend, opts = {}) => postJSON(API_CONFIG.endpoints.nodeBackendsInstall(id), {
    backend,
    ...(opts.uri ? { uri: opts.uri } : {}),
    ...(opts.name ? { name: opts.name } : {}),
    ...(opts.alias ? { alias: opts.alias } : {}),
    ...(opts.backend_galleries ? { backend_galleries: opts.backend_galleries } : {}),
  }),
  // upgradeBackend force-reinstalls a gallery backend on a single node. This
  // is a distinct endpoint from installBackend: the worker treats install as
  // "ensure installed" and no-ops when the backend already exists on disk,
  // so an upgrade dispatched through install would silently do nothing.
  upgradeBackend: (id, backend) => postJSON(API_CONFIG.endpoints.nodeBackendsUpgrade(id), { backend }),
  deleteBackend: (id, backend) => postJSON(API_CONFIG.endpoints.nodeBackendsDelete(id), { backend }),
  getBackendLogs: (id) => fetchJSON(API_CONFIG.endpoints.nodeBackendLogs(id)),
  getBackendLogLines: (id, modelId, run) => fetchJSON(withRun(API_CONFIG.endpoints.nodeBackendLogsModel(id, modelId), run)),
  // What this frontend last read of the log, for a worker that does not answer.
  // 404 when it read nothing.
  getLastBackendLog: (id, modelId) => fetchJSON(`${API_CONFIG.endpoints.nodeBackendLogsModel(id, modelId)}/last-known`),
  unloadModel: (id, modelName) => postJSON(API_CONFIG.endpoints.nodeModelsUnload(id), { model_name: modelName }),
  getLabels: (id) => fetchJSON(API_CONFIG.endpoints.nodeLabels(id)),
  mergeLabels: (id, labels) => fetchJSON(API_CONFIG.endpoints.nodeLabels(id), { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(labels) }),
  deleteLabel: (id, key) => fetchJSON(API_CONFIG.endpoints.nodeLabelKey(id, key), { method: 'DELETE' }),
  // Set a sticky admin override for the per-node replica cap. The override
  // is preserved across worker restarts; call resetMaxReplicasPerModel to
  // hand control back to the worker's CLI flag.
  updateMaxReplicasPerModel: (id, value) => fetchJSON(API_CONFIG.endpoints.nodeMaxReplicasPerModel(id), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ value }),
  }),
  resetMaxReplicasPerModel: (id) => fetchJSON(API_CONFIG.endpoints.nodeMaxReplicasPerModel(id), {
    method: 'DELETE',
  }),
  // Declare a node a split server (it may serve model-split workers), or
  // clear it, which detaches its workers. An explicit admin action only.
  setSplitServer: (id, on) => fetchJSON(API_CONFIG.endpoints.nodeSplitServer(id), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ split_server: on }),
  }),
  // Set a sticky admin override for the per-node VRAM allocation budget. The
  // value is a string ("80%" or "12GB"); resolution to a byte ceiling happens
  // server-side. Call resetVramBudget to clear the override entirely.
  updateVramBudget: (id, value) => fetchJSON(API_CONFIG.endpoints.nodeVramBudget(id), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ value }),
  }),
  resetVramBudget: (id) => fetchJSON(API_CONFIG.endpoints.nodeVramBudget(id), {
    method: 'DELETE',
  }),
  // Sticky admin override of the node's routing weight (integer >= 1, default
  // 100). It applies to the next routing decision; resetWeight restores the
  // default.
  updateWeight: (id, weight) => fetchJSON(API_CONFIG.endpoints.nodeWeight(id), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ weight }),
  }),
  resetWeight: (id) => fetchJSON(API_CONFIG.endpoints.nodeWeight(id), {
    method: 'DELETE',
  }),
  // The memory limits a node runs with, each with its source (override,
  // worker, cluster, default). setLimits sends only the keys that change;
  // resetLimits clears every override of the node.
  getLimits: (id) => fetchJSON(API_CONFIG.endpoints.nodeLimits(id)),
  setLimits: (id, limits) => fetchJSON(API_CONFIG.endpoints.nodeLimits(id), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(limits),
  }),
  resetLimits: (id) => fetchJSON(API_CONFIG.endpoints.nodeLimits(id), {
    method: 'DELETE',
  }),
  listScheduling: () => fetchJSON(API_CONFIG.endpoints.nodesScheduling),
  allModels: () => fetchJSON(API_CONFIG.endpoints.nodesModels),
  setScheduling: (config) => postJSON(API_CONFIG.endpoints.nodesScheduling, config),
  deleteScheduling: (model) => fetchJSON(API_CONFIG.endpoints.nodesSchedulingModel(model), { method: 'DELETE' }),
}

// File to base64 helper
export function fileToBase64(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => {
      const base64 = reader.result.split(',')[1] || reader.result
      resolve(base64)
    }
    reader.onerror = reject
    reader.readAsDataURL(file)
  })
}

// Multipart requests must let the browser set the boundary.
export const diarizationApi = {
  run: async ({ file, model, profiles = false }) => {
    const body = new FormData()
    body.append('file', file)
    body.append('model', model)
    if (profiles) {
      body.append('include_speaker_profiles', 'true')
      body.append('include_text', 'true')
      body.append('response_format', 'verbose_json')
    }
    return handleResponse(await fetch(apiUrl('/v1/audio/diarization'), { method: 'POST', body }))
  },
}

// Sharing of the resource kinds that are not add-ons (/api/shares). It goes
// through the add-on client, so its errors have the same kinds as an add-on
// grant call and the share dialog reads both alike. Pair it with
// kindShareClient (components/share/shareClients.js) for the dialog.
export const sharesApi = createSharesApi(addonsApi)
export const folderSharesApi = createFolderSharesApi(addonsApi)

// Sharing of one page of the person's own pages, with named people or everyone.
export const pageSharesApi = createPageSharesApi(addonsApi)
