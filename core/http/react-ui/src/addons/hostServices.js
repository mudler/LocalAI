import * as React from 'react'
import { createPortal } from 'react-dom'
import Icon from '../components/Icon'
import i18n from '../i18n'
import { addonsApi } from '../utils/addonsClient'
import { chatTriggersApi } from '../utils/api'
import { resourceRequest, dispatchArgs } from './resourceCalls'
import { userSettingsRequest } from './userSettingsCalls'
import { remindersRequest } from './remindersCalls'
import {
  Button, Spinner, EmptyState, Badge, Stack, Text,
  Section, Field, Select, TextInput, Switch, Choice, Callout, Notice, StatusChip, List, ListRow, Code, Actions, Table, ExternalLink,
  PageHeader, ConfirmDialog, SideSheet, SidePane, PaneLayout, ActionMenu, ErrorWithTraceLink, ModelSelector, MediaInput, WaveformPlayer,
  DistributionBars, EmbeddingInspector, TabSwitch, ShareDialog, ConnectionShareDialog, ConnectionLogin, RoleBadge, SharedByBadge,
} from './hostComponents'
import LoadingSpinner from '../components/LoadingSpinner'
import Modal from '../components/Modal'
import Lightbox from '../components/Lightbox'
import ModelPicker from '../components/ModelPicker'
import { useMediaCapture, audioBufferToWavBlob } from '../hooks/useMediaCapture'
import { useModels } from '../hooks/useModels'
import { useResources } from '../hooks/useResources'
import { useVoiceProfiles } from '../hooks/useVoiceProfiles'
import { useOperations } from '../hooks/useOperations'
import { useMCPClient } from '../hooks/useMCPClient'
import useObjectUrl from '../hooks/useObjectUrl'
import { useDelayedAction } from '../hooks/useDelayedAction'
import { basePath, apiUrl } from '../utils/basePath'
import { artifactDownloadPath, artifactStatusPath, validArtifactId } from './artifactFacts'
import ArtifactCard from './ArtifactCard'
import ArtifactViewer from './ArtifactViewer'

// The real host services behind the SDK (see sdk.js for what an add-on gets).

function themeMode() {
  const t = document.documentElement.getAttribute('data-theme')
  return t === 'light' ? 'light' : 'dark'
}

function subscribeTheme(fn) {
  const observer = new MutationObserver(() => fn(themeMode()))
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  return () => observer.disconnect()
}

function subscribeLanguage(fn) {
  const handler = (lng) => fn(String(lng || 'en'))
  i18n.on('languageChanged', handler)
  return () => i18n.off('languageChanged', handler)
}

// The gateway client. Both calls carry the add-on and the generation the SDK
// is bound to; the server denies a stale one whatever the page holds.
const gatewayApi = {
  async artifactBlob(id, signal) {
    if (!validArtifactId(id)) throw new TypeError('Invalid artifact identifier')
    for (let attempt = 0; attempt < 120; attempt++) {
      signal?.throwIfAborted()
      const record = await addonsApi.call(artifactStatusPath(id), { signal })
      if (record.state === 'complete') {
        if (record.size > 512 * 1024 * 1024) throw new Error('Asset exceeds the preview limit')
        const response = await fetch(apiUrl(artifactDownloadPath(id)), { signal, credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store' })
        if (!response.ok) throw new Error(`Asset unavailable: HTTP ${response.status}`)
        return response.blob()
      }
      if (record.state !== 'transferring') throw new Error('Asset transfer failed or expired')
      await new Promise(resolve => setTimeout(resolve, 500))
    }
    throw new Error('Asset transfer is still pending; try again')
  },
  dispatch(body, signal) {
    return addonsApi.dispatch(dispatchArgs(body), signal)
  },
  dispatchFile(body, signal) {
    return addonsApi.dispatchFile(dispatchArgs(body), signal)
  },
  async propose(body, signal) {
    return addonsApi.call('/api/addons/proposals', { method: 'POST', body, signal })
  },
  // A resource management call. The route, the method and the own-session
  // confirmation header come from resourceRequest, never from the add-on.
  async resource(call, signal) {
    const r = resourceRequest(call)
    return addonsApi.call(r.path, { method: r.method, body: r.body, headers: r.headers, signal })
  },
  // The per-person settings of one add-on, over the same shaping rule.
  async userSettings(call, signal) {
    const r = userSettingsRequest(call)
    return addonsApi.call(r.path, { method: r.method, body: r.body, headers: r.headers, signal })
  },
  async reminderSettings(call, signal) {
    const r = remindersRequest(call)
    return addonsApi.call(r.path, { method: r.method, body: r.body, headers: r.headers, signal })
  },
}

export const host = Object.freeze({
  React,
  components: {
    Button, Spinner, EmptyState, Badge, Stack, Text, ArtifactCard, ArtifactViewer,
    Section, Field, Select, TextInput, Switch, Choice, Callout, Notice, StatusChip, List, ListRow, Code, Actions, Table, ExternalLink,
    PageHeader, ConfirmDialog, SideSheet, SidePane, PaneLayout, ActionMenu, ErrorWithTraceLink, ModelSelector, MediaInput, WaveformPlayer,
    DistributionBars, EmbeddingInspector, TabSwitch, ShareDialog, ConnectionShareDialog, ConnectionLogin, RoleBadge, SharedByBadge,
    LoadingSpinner, Modal, Lightbox, ModelPicker, HomeModelPicker: ModelPicker,
  },
  hooks: {
    useMediaCapture, useObjectUrl, useDelayedAction, audioBufferToWavBlob,
    useModels, useResources, useVoiceProfiles, useOperations, useMCPClient,
  },
  createPortal,
  basePath,
  Icon,
  theme: { mode: themeMode, subscribe: subscribeTheme },
  language: () => i18n.language || 'en',
  subscribeLanguage,
  api: gatewayApi,
  reminders: (source) => chatTriggersApi.sourceReminders(source).then((r) => r.reminders || []),
  skipReminder: (source, watchId, id) => chatTriggersApi.patchReminder(watchId, id, { skip: true }, source),
})
