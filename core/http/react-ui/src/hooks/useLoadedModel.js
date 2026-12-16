import { useEffect, useMemo, useSyncExternalStore } from 'react'
import { systemApi } from '../utils/api'
import { autofitOf } from '../utils/autofit'
import { engineDefaultsOf } from '../utils/engineDefaults'
import { createLoadedModelStore } from '../utils/loadedModelStore'

const store = createLoadedModelStore({ read: () => systemApi.info() })
const never = () => () => {}

const NOTHING = { status: 'unknown', fit: null, defaults: null }

/** After a model's configuration was saved: read until its report changes. */
export const watchLoadedModel = (model) => store.watch(model)

/** After a model was loaded or stopped. */
export const refreshLoadedModels = () => store.refresh({ fresh: true })

// What the loaded model reports in GET /system: the memory fit
// (utils/autofit.js) and the engine defaults (utils/engineDefaults.js).
// status is 'unknown' while unread or when the read failed, so nothing claims
// the model is not loaded before the server said so.
export function useLoadedModel(model) {
  const list = useSyncExternalStore(model ? store.subscribe : never, store.snapshot)

  // A model may be loaded from another tab or by a chat request.
  useEffect(() => {
    if (!model) return undefined
    const onVisible = () => { if (document.visibilityState === 'visible') store.refresh() }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [model])

  return useMemo(() => {
    if (!model || !list) return NOTHING
    return {
      status: list.some(m => m?.id === model) ? 'loaded' : 'unloaded',
      fit: autofitOf(list, model),
      defaults: engineDefaultsOf(list, model),
    }
  }, [model, list])
}
