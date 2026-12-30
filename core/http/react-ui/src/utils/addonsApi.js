// Client of the add-on routes. The server is the authority for every answer:
// this module only shapes requests, classifies responses and keeps one
// operation identity per user action. It takes `fetch` and `base` so the node
// unit tests drive it without a browser.
import { classifyResponse, newOperationId } from '../components/catalog/catalogState.js'
import { classifyRecovery } from '../components/addons/recoveryState.js'
import { classifyUpdate } from '../components/addons/updateState.js'
import { classifyUndo } from './addonUndo.js'

export class AddonsError extends Error {
  constructor(info) {
    super(info.message || info.kind)
    this.name = 'AddonsError'
    this.kind = info.kind
    this.status = info.status || 0
    this.operationId = info.operationId || ''
    this.blockedBy = info.blockedBy || ''
    this.type = info.type || ''
    // The step of a backend install that failed, when the host named one.
    this.phase = info.phase || ''
    // The rest of a typed refusal (for example the true operation list of a
    // stale approval), kept as the owner sent it.
    this.details = info.details || null
  }
}

const PHASES_DONE = new Set(['completed', 'failed'])

// OperationStatus has Go field names on the wire; the page uses lower camel.
export function normalizeOperation(payload) {
  const p = payload && typeof payload === 'object' ? payload : {}
  return {
    operationId: p.OperationID || p.operationId || '',
    addonId: p.AddonID || p.addonId || '',
    phase: p.Phase || p.phase || '',
    stage: p.stage || '',
    failureCode: p.failureCode || '',
    generation: Number(p.Generation ?? p.generation ?? 0),
    runtimeState: p.runtimeState || '',
    // The job of /api/operations that carries an upgrade waiting in the queue.
    jobId: p.jobId || p.JobID || '',
  }
}

export function isFinalPhase(phase) {
  return PHASES_DONE.has(phase)
}

// The library source routes answer 404 (no such source), 409 (the same kind
// and URL twice, a taken id) and 400 with a reason of their own; the page shows
// that reason as a refusal of the request.
export function classifyLibrary(status, body) {
  const base = classifyResponse(status, body)
  if (status === 404 || status === 409) return { ...base, kind: 'invalid', status }
  return base
}

export function createAddonsApi({ fetch: fetchImpl, base = p => p } = {}) {
  const doFetch = (...args) => (fetchImpl || globalThis.fetch)(...args)

  async function call(path, { method = 'GET', body, signal, headers: extra, classify = classifyResponse } = {}) {
    let response
    try {
      // A form goes as it is: the browser writes the multipart boundary.
      const form = typeof FormData !== 'undefined' && body instanceof FormData
      response = await doFetch(base(path), {
        method,
        signal,
        headers: { ...(body === undefined || form ? { Accept: 'application/json' } : { Accept: 'application/json', 'Content-Type': 'application/json' }), ...(extra || {}) },
        body: body === undefined ? undefined : form ? body : JSON.stringify(body),
        credentials: 'same-origin',
      })
    } catch (e) {
      if (e && e.name === 'AbortError') throw e
      throw new AddonsError({ kind: 'network', message: e && e.message })
    }
    let data = null
    try { data = await response.json() } catch { data = null }
    if (!response.ok) throw new AddonsError(classify(response.status, data))
    return data
  }

  // A typed dispatch. The operation identifier is the caller's: one per user
  // action, kept across retries.
  async function dispatch({ operationId, action, addonId = '', generation = 0, args = {}, resourceId = '' }, signal) {
    const out = await call('/api/addons/dispatch', {
      method: 'POST',
      signal,
      body: { operationId, addonId, generation, action, arguments: args, ...(resourceId ? { resourceId } : {}) },
    })
    return out && out.payload !== undefined ? out.payload : null
  }

  // A typed read that may answer with private files. The add-on's output
  // handles never reach the browser: the owner replaced each by a host
  // artifact identifier, and only that identifier with the name, media type
  // and size the host recorded is returned here. Anything else of the answer
  // is the add-on's own payload, as for a plain read.
  async function dispatchFile({ operationId, action, addonId = '', generation = 0, args = {}, resourceId = '' }, signal) {
    const out = await call('/api/addons/dispatch', {
      method: 'POST',
      signal,
      body: { operationId, addonId, generation, action, arguments: args, ...(resourceId ? { resourceId } : {}) },
    })
    const files = []
    for (const o of Array.isArray(out && out.outputs) ? out.outputs : []) {
      if (o && typeof o.handle === 'string' && /^a[0-9a-f]{32}$/.test(o.handle) && files.length < 4) {
        files.push({ id: o.handle, name: String(o.name || '').slice(0, 200), mediaType: String(o.mediaType || '').slice(0, 100), size: Number.isFinite(o.size) ? o.size : 0 })
      }
    }
    return { files, payload: out && out.payload !== undefined ? out.payload : null }
  }

  const api = {
    call,
    dispatch,
    dispatchFile,
    apps: {
      async list(signal) {
        return (await api.apps.read(signal)).apps
      },
      // The server fails closed: when the owner does not answer it sends a
      // typed 503, never an older list. A page that wants to keep showing its
      // last list keeps it in its own memory.
      async read(signal) {
        const out = await call('/api/addons/apps', { signal })
        // `setup` is the setup page, which only administrators are told of.
        // `blockedShares` is what was shared with this person in add-ons they
        // may not use.
        return { apps: Array.isArray(out?.apps) ? out.apps : [], ...(out?.setup ? { setup: out.setup } : {}), ...(Array.isArray(out?.blockedShares) && out.blockedShares.length > 0 ? { blockedShares: out.blockedShares } : {}) }
      },
      async start(id, { operationId, generation }, signal) {
        const out = await call(`/api/addons/apps/${encodeURIComponent(id)}/start`, { method: 'POST', body: { operationId, generation }, signal })
        return normalizeOperation(out?.payload)
      },
      async stop(id, { operationId, generation }, signal) {
        const out = await call(`/api/addons/apps/${encodeURIComponent(id)}/stop`, { method: 'POST', body: { operationId, generation }, signal })
        return normalizeOperation(out?.payload)
      },
    },
    // The undo of one change a chat made at once, by the person's own action.
    // The confirmation header names the resource, which only a same-origin
    // fetch of this page can set; a tool or an API key cannot.
    changes: {
      undo(resourceId, changeId, { operationId, generation }, signal) {
        return call(`/api/addons/resources/${encodeURIComponent(resourceId)}/changes/${encodeURIComponent(changeId)}/undo`, {
          method: 'POST', body: { operationId, generation }, signal, classify: classifyUndo,
          headers: { 'X-LocalAI-Confirm': resourceId },
        })
      },
    },
    // Data recovery of one add-on. Every mutation is the administrator's own
    // action: the operation ID is also the confirmation header, which only a
    // same-origin fetch of the host's own page can set.
    recovery: {
      portable(action, body, signal) {
        return call(`/api/addons/recovery/portable/${action}`, {
          method: 'POST', body, signal, classify: classifyRecovery,
          headers: { 'X-LocalAI-Confirm': body.operationId },
        })
      },
      status(id, signal) {
        return call(`/api/addons/${encodeURIComponent(id)}/recovery`, { signal, classify: classifyRecovery })
      },
      // The add-ons that are not installed and still have data here.
      async retained(signal) {
        const out = await call('/api/addons/recovery/retained', { signal, classify: classifyRecovery })
        return Array.isArray(out?.addons) ? out.addons : []
      },
      mutate(id, route, body, signal) {
        return call(`/api/addons/${encodeURIComponent(id)}/${route}`, {
          method: 'POST', body, signal, classify: classifyRecovery,
          headers: { 'X-LocalAI-Confirm': body.operationId },
        })
      },
      backup(id, { operationId }, signal) { return api.recovery.mutate(id, 'recovery/backup', { operationId }, signal) },
      verify(id, { operationId, backupId }, signal) { return api.recovery.mutate(id, 'recovery/verify', { operationId, backupId }, signal) },
      restore(id, body, signal) { return api.recovery.mutate(id, 'recovery/restore', body, signal) },
      deleteBackup(id, { operationId, backupId }, signal) { return api.recovery.mutate(id, 'recovery/delete-backup', { operationId, backupId }, signal) },
      prune(id, { operationId }, signal) { return api.recovery.mutate(id, 'recovery/prune', { operationId }, signal) },
      purge(id, body, signal) { return api.recovery.mutate(id, 'purge', body, signal) },
    },
    // Backends of the libraries. The library entry is resolved by the server;
    // the request names the entry and nothing else. The install runs as a job
    // of the host, the same kind the backend gallery uses: the request answers
    // with the job and GET /backends/jobs/{id} reports the step it is in.
    backends: {
      async installed(signal) {
        const out = await call('/backends', { signal })
        const list = Array.isArray(out) ? out : (Array.isArray(out?.backends) ? out.backends : [])
        return list.map(b => ({
          id: b.Name || b.name || '',
          library: b.Metadata?.library || '',
          version: b.Metadata?.version || '',
          digest: b.Metadata?.digest || '',
        })).filter(b => b.id)
      },
      // Installed library backends that have a newer build in their library.
      // The host reads its cached index; nothing is installed.
      async updates(signal) {
        const out = await call('/backends/library/updates', { signal })
        return Array.isArray(out?.updates) ? out.updates : []
      },
      // Starts the install and follows the job to its end. onStatus gets every
      // status of the job. It resolves with the final status and throws an
      // AddonsError for a refusal of the request or a failed job. `signal`
      // ends the following only: the request that starts the job is sent
      // whatever the page does next, so one click never needs the page open.
      async install({ sourceId, name, version }, signal, { onStatus, pollMs = 500 } = {}) {
        const job = await call('/backends/library/install', { method: 'POST', body: { sourceId, name, version } })
        const id = job && job.id
        if (!id) return job
        for (;;) {
          const status = await call(`/backends/jobs/${encodeURIComponent(id)}`, { signal })
          if (onStatus) onStatus(status)
          if (status && status.processed) {
            if (status.error) throw new AddonsError({ kind: 'install', message: String(status.error).replace(/^error: /, ''), phase: status.phase })
            return status
          }
          await new Promise((resolve, reject) => {
            const timer = setTimeout(resolve, pollMs)
            if (signal) signal.addEventListener('abort', () => { clearTimeout(timer); reject(new DOMException('aborted', 'AbortError')) }, { once: true })
          })
        }
      },
    },
    // Update detection and the explicit upgrade. The status is the owner's
    // answer and the page never derives it. Check and upgrade are the
    // administrator's own action: the operation ID is also the confirmation
    // header, which only a same-origin fetch of the host's own page can set.
    updates: {
      status(id, signal) {
        return call(`/api/addons/${encodeURIComponent(id)}/update`, { signal, classify: classifyUpdate })
      },
      check(id, { operationId }, signal) {
        return call(`/api/addons/${encodeURIComponent(id)}/update/check`, {
          method: 'POST', body: { operationId }, signal, classify: classifyUpdate,
          headers: { 'X-LocalAI-Confirm': operationId },
        })
      },
      async upgrade(id, body, signal) {
        const out = await call(`/api/addons/${encodeURIComponent(id)}/upgrade`, {
          method: 'POST', body, signal, classify: classifyUpdate,
          headers: { 'X-LocalAI-Confirm': body.operationId },
        })
        return normalizeOperation(out?.payload)
      },
    },
    // The library sources of all three kinds: the store `local-ai library`
    // edits. Administrators only; the host checks that on every call.
    library: {
      async list(signal) {
        const out = await call('/api/library/sources', { signal, classify: classifyLibrary })
        return {
          sources: Array.isArray(out?.sources) ? out.sources : [],
          officialLibraries: out?.officialLibraries !== false,
        }
      },
      add(source, signal) {
        return call('/api/library/sources', { method: 'POST', body: source, signal, classify: classifyLibrary })
      },
      // Replaces the mirrors of a model or backend source.
      update(id, body, signal) {
        return call(`/api/library/sources/${encodeURIComponent(id)}`, { method: 'PUT', body, signal, classify: classifyLibrary })
      },
      setEnabled(id, enabled, signal) {
        return call(`/api/library/sources/${encodeURIComponent(id)}/${enabled ? 'enable' : 'disable'}`, { method: 'POST', signal, classify: classifyLibrary })
      },
      remove(id, signal) {
        return call(`/api/library/sources/${encodeURIComponent(id)}`, { method: 'DELETE', signal, classify: classifyLibrary })
      },
    },
    // Reads the original operation by its own identifier. It never submits.
    async operationStatus(operationId, addonId, signal) {
      const payload = await dispatch({ operationId, action: 'operation-status', addonId }, signal)
      return normalizeOperation(payload)
    },
    async installed(signal) {
      const payload = await dispatch({ operationId: newOperationId(), action: 'addons-installed' }, signal)
      // Absence in a complete list means uninstall. An incomplete answer
      // must never be mistaken for an empty installation.
      if (!Array.isArray(payload?.addons) || payload.addons.some(rec => !rec?.id)) throw new AddonsError({ kind: 'unavailable' })
      return payload.addons
    },
  }
  return api
}

// Wire an Add-ons catalog adapter over the client. Entries are the library
// releases for the owner target platform; an entry's `id` is its key, which the
// details call resolves exactly as an install would.
export function createAddonsCatalogAdapter(api, { pageSize = 24 } = {}) {
  // A library entry names its identifier id; addonId is the legacy spelling.
  const toEntry = (release) => ({
    key: `${release.sourceId}/${release.id ?? release.addonId}/${release.version}`,
    id: release.id ?? release.addonId,
    title: release.name || (release.id ?? release.addonId),
    description: release.description || release.ui?.description || '',
    // The other languages of the title and description, from the library.
    titles: release.ui?.titles || {},
    descriptions: release.ui?.descriptions || {},
    version: release.version,
    sourceId: release.sourceId,
    // True only when the host stamped the entry as coming from the official
    // library. A host that does not send it leaves the dialog warning.
    official: release.official === true,
    // Who signed it, for a non-official library that pins a signer. The host
    // stamps it; the page only shows it.
    signer: typeof release.signer === 'string' ? release.signer : '',
    // The kind of the entry: addon when the library does not say.
    kind: release.kind || 'addon',
    alias: release.alias || '',
    // A short text from the add-on: what it needs before it works.
    setup: typeof release.setup === 'string' ? release.setup : '',
    channel: release.channel || '',
    digest: release.digest || '',
    platform: { os: release.os, arch: release.arch },
    policy: release.policy || { requireSignature: false },
    ui: release.ui || null,
    // What the add-on brings to chat, with the names of the installed view.
    toolCount: Number.isFinite(release.toolCount) ? release.toolCount : 0,
    tools: Array.isArray(release.tools) ? release.tools : [],
    // The built-in chat tools the add-on replaces (bash, say), for the warning
    // of the install dialog.
    shadows: Array.isArray(release.shadows) ? release.shadows : [],
    // The built-in skills the add-on replaces (xlsx, say), for the same warning.
    skillShadows: Array.isArray(release.skillShadows) ? release.skillShadows : [],
  })
  async function search(kind, query, signal) {
    const offset = ((Number(query?.page) || 1) - 1) * pageSize
    const payload = await api.dispatch({
      operationId: newOperationId(),
      action: 'catalog-search',
      args: { text: query?.text || '', kind, sourceId: query?.sourceId || '', offset, limit: pageSize },
    }, signal)
    const releases = (Array.isArray(payload?.releases) ? payload.releases : []).filter(r =>
      (r.kind || 'addon') === kind && (kind !== 'backend' || !query?.sourceId || r.sourceId === query.sourceId))
    // The libraries the owner could not read. The entries of the others are
    // in the page; each failed one says why, and when it last loaded.
    const failed = (Array.isArray(payload?.failed) ? payload.failed : []).map(f => ({
      sourceId: String(f?.sourceId || ''),
      name: String(f?.name || f?.sourceId || ''),
      error: String(f?.error || ''),
      lastSuccess: f?.lastSuccess || '',
    }))
    return { entries: releases.map(toEntry), total: Number(payload?.total) || 0, offset, failed }
  }
  return {
    kind: 'addons',
    pageSize,
    search: (query, signal) => search('addon', query, signal),
    searchBackends: (query, signal) => search('backend', query, signal),
    async details(key, signal) {
      const [sourceId, addonId, version] = String(key).split('/')
      const payload = await api.dispatch({
        operationId: newOperationId(),
        action: 'catalog-details',
        addonId,
        args: { sourceId, version },
      }, signal)
      return { ...toEntry({ ...payload.release, sourceId: payload.release?.sourceId || sourceId }), installed: payload.installed || null }
    },
    // Every library source, of the add-on, backend and model kinds, shipped
    // defaults and removed defaults included.
    async listSources(signal) {
      return (await api.library.list(signal)).sources
    },
    async addSource(source, signal) {
      return api.library.add(source, signal)
    },
    async setSourceEnabled(id, enabled, signal) {
      return api.library.setEnabled(id, enabled, signal)
    },
    async updateSource(id, body, signal) {
      return api.library.update(id, body, signal)
    },
    async removeSource(id, signal) {
      return api.library.remove(id, signal)
    },
    // The source is sent as the editor built it: a reference, never a secret.
    // `operationId` is the caller's, kept across retries of one save.
    async saveSource(source, signal, operationId = newOperationId()) {
      return api.dispatch({ operationId, action: 'catalog-source-save', args: source }, signal)
    },
    async refreshSource(id, signal, operationId = newOperationId()) {
      return api.dispatch({ operationId, action: 'catalog-source-refresh', args: { sourceId: id } }, signal)
    },
    // Add-on lifecycle is its own action set; it never reuses the backend
    // gallery's install and delete calls.
    async submitLifecycle(command, signal) {
      const args = {}
      if (command.sourceId) args.sourceId = command.sourceId
      if (command.version) args.version = command.version
      const payload = await api.dispatch({
        operationId: command.operationId,
        action: command.action,
        addonId: command.addonId,
        generation: command.generation || 0,
        args,
      }, signal)
      return normalizeOperation(payload)
    },
  }
}
