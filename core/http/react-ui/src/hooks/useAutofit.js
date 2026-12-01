import { useEffect, useState } from 'react'
import { systemApi } from '../utils/api'
import { autofitOf } from '../utils/autofit'

// What llama.cpp's memory fit decided for a loaded model: the memory_fit
// object of its entry in GET /system (utils/autofit.js). Read once per model
// when asked; null while unread, when the model is not loaded, or when the
// server reports nothing.
export function useAutofit(model, enabled = true) {
  const [fit, setFit] = useState(null)
  useEffect(() => {
    setFit(null)
    if (!model || !enabled) return undefined
    let cancelled = false
    systemApi.info()
      .then(info => { if (!cancelled) setFit(autofitOf(info?.loaded_models, model)) })
      .catch(() => { /* no reading: the lines stay hidden */ })
    return () => { cancelled = true }
  }, [model, enabled])
  return fit
}
