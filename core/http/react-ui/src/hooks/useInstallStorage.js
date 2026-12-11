import { useCallback, useEffect, useRef, useState } from 'react'
import { modelsApi, storageApi } from '../utils/api'
import { galleryInstallSize, planNeedsNotice } from '../utils/installStorage'

// The dry run of an install of `sizeBytes`, when it has something to say.
export function useInstallPlan(sizeBytes) {
  const [held, setHeld] = useState({ size: 0, plan: null })

  useEffect(() => {
    if (!sizeBytes) return undefined
    let cancelled = false
    storageApi.installPlan(sizeBytes)
      .then(plan => { if (!cancelled) setHeld({ size: sizeBytes, plan: planNeedsNotice(plan) ? plan : null }) })
      .catch(() => { if (!cancelled) setHeld({ size: sizeBytes, plan: null }) })
    return () => { cancelled = true }
  }, [sizeBytes])

  // A plan for another size is not an answer about this one.
  return sizeBytes && held.size === sizeBytes ? held.plan : null
}

// The known download size of the build a gallery install would fetch, or 0.
export function useGalleryInstallSize({ name, hasVariants, estimate, enabled }) {
  const [held, setHeld] = useState({ name: '', size: 0 })

  useEffect(() => {
    if (!enabled || !name || !estimate) return undefined
    let cancelled = false
    galleryInstallSize(modelsApi, { name, hasVariants, estimate })
      .then(size => { if (!cancelled) setHeld({ name, size }) })
      .catch(() => { if (!cancelled) setHeld({ name, size: 0 }) })
    return () => { cancelled = true }
  }, [enabled, name, hasVariants, estimate])

  return enabled && held.name === name ? held.size : 0
}

// For an install started where no heads-up line is on screen (a table row, a
// build in a list): asks first when it would delete models or cannot fit.
//
//   guard(key, size, proceed)  size is a number or a function returning a
//                              promise of one; proceed runs the install
//   pending                    { plan, proceed } while the question is open
export function useInstallGuard(isAdmin) {
  const [reclaimOn, setReclaimOn] = useState(false)
  const [pending, setPending] = useState(null)
  const asking = useRef(new Set())

  useEffect(() => {
    if (!isAdmin) return undefined
    let cancelled = false
    storageApi.status()
      .then(status => {
        if (cancelled) return
        const models = status?.categories?.find(c => c.category === 'models')
        setReclaimOn(!!(models?.available && models.enabled))
      })
      .catch(() => {})
    return () => { cancelled = true }
  }, [isAdmin])

  const guard = useCallback(async (key, size, proceed) => {
    // With reclaim off nothing is asked, so the install starts at once.
    if (!reclaimOn) { proceed(); return }
    if (asking.current.has(key)) return
    asking.current.add(key)
    try {
      const bytes = typeof size === 'function' ? await size() : size
      if (bytes) {
        const plan = await storageApi.installPlan(bytes)
        if (planNeedsNotice(plan)) { setPending({ plan, proceed }); return }
      }
    } catch {
      // No answer is no warning: the server still checks before it downloads.
    } finally {
      asking.current.delete(key)
    }
    proceed()
  }, [reclaimOn])

  return { guard, pending, reclaimOn, close: useCallback(() => setPending(null), []) }
}
