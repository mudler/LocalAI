import { useContext, useEffect, useMemo, useState } from 'react'
import { chatConnectorsApi, chatTriggersApi } from '../utils/api'
import { RegistryContext, EMPTY_LIST } from '../addons/registryContext'
import { localizedText } from '../components/addons/addonState'

const EMPTY = { connectors: [], connectorKinds: [], triggers: [] }

// The lists that name what started a chat: the connector bindings (and the
// kinds the add-ons serve) and the triggers. Each read is best effort: a
// server with connectors or triggers off answers 409, and the chats of that
// origin are then named by their kind. Nothing is read until `enabled`. The
// installed add-ons, which name the add-ons' agent runs, come from the add-on
// registry, which this hook asks to read them.
export function useOriginContext(enabled) {
  const [ctx, setCtx] = useState(EMPTY)

  useEffect(() => {
    if (!enabled) return undefined
    let live = true
    Promise.all([
      chatConnectorsApi.list().catch(() => null),
      chatConnectorsApi.kinds().catch(() => null),
      chatTriggersApi.list().catch(() => null),
    ]).then(([connectors, kinds, triggers]) => {
      if (!live) return
      setCtx({
        connectors: connectors?.connectors || [],
        connectorKinds: kinds?.kinds || [],
        triggers: triggers?.triggers || [],
      })
    })
    return () => { live = false }
  }, [enabled])

  const registry = useContext(RegistryContext)
  // The chats of an add-on's runs are named after the add-on: the list of the
  // add-ons is read while the page needs it.
  const acquire = registry ? registry.acquire : null
  const allowed = registry ? registry.allowed : false
  useEffect(() => (enabled && acquire && allowed ? acquire() : undefined), [enabled, acquire, allowed])
  const apps = registry ? registry.apps : EMPTY_LIST
  const language = registry ? registry.language : 'en'
  const addons = useMemo(() => (apps || []).map((a) => ({ id: a.id, title: localizedText(a, 'title', language) || a.id })), [apps, language])
  return useMemo(() => ({ ...ctx, addons }), [ctx, addons])
}
