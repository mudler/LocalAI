import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { cleanWidgets, widgetList, wellKnownProblem } from '../utils/wellKnown'
import { sectionsAfter, withOverlay } from '../utils/homeCustomise'

// useHomeCustomise changes the sections and the widgets of home.json for the
// Customise panel of Home, and shows each change at once.
//
//   wk       useWellKnown('home')
//   onError  (message) called when a save did not go through
//
// It returns the document to draw (the saved one with the changes that are
// still on their way put on top), and commit(change) to make one:
//   change.sections  a patch for mergeSections (see homeSections.js)
//   change.widgets   (widgets) => widgets, from the current list
// Saves go one after the other, so two quick switches never overwrite each
// other. A save that conflicts with a newer file is made again on top of it
// once. A save that fails is shown as an error and the page returns to what
// the server holds.
export function useHomeCustomise(wk, { onError } = {}) {
  const { t } = useTranslation('workspace')
  const [overlay, setOverlay] = useState(null)
  const overlayRef = useRef(null)
  const chain = useRef(Promise.resolve())
  const pending = useRef(0)
  // Bumped by a failure: saves queued before it are dropped, they were built on
  // top of the change that failed.
  const epoch = useRef(0)
  const wkRef = useRef(wk)
  wkRef.current = wk
  const errorRef = useRef(onError)
  errorRef.current = onError

  const doc = useMemo(() => withOverlay(wk.doc, overlay), [wk.doc, overlay])
  const docRef = useRef(doc)
  docRef.current = doc

  const setBoth = (next) => { overlayRef.current = next; setOverlay(next) }

  const commit = useCallback((change) => {
    const current = docRef.current
    if (!current) return Promise.resolve(false)
    const next = {}
    if (change.sections) next.sections = sectionsAfter(current.data?.sections, change.sections)
    if (change.widgets) next.widgets = change.widgets(widgetList(current))
    setBoth({ ...(overlayRef.current || {}), ...next })

    const mine = epoch.current
    pending.current++
    const run = async () => {
      if (mine !== epoch.current) return false
      const send = async (values) => wkRef.current.save(values)
      const values = {}
      if ('sections' in next) values.sections = next.sections
      if ('widgets' in next) values.widgets = cleanWidgets(next.widgets)
      try {
        try {
          await send(values)
        } catch (e) {
          if (!e?.conflict) throw e
          // Someone changed the file meanwhile: apply this change to the newer one.
          await wkRef.current.reload()
          const fresh = wkRef.current.doc
          const again = {}
          if (change.sections) again.sections = sectionsAfter(fresh?.data?.sections, change.sections)
          if (change.widgets) again.widgets = cleanWidgets(change.widgets(widgetList(fresh)))
          await send(again)
        }
        return true
      } catch (e) {
        epoch.current++
        setBoth(null)
        errorRef.current?.(wellKnownProblem(e, t).message)
        return false
      } finally {
        pending.current--
        if (pending.current === 0) setBoth(null)
      }
    }
    const result = chain.current.then(run)
    chain.current = result.catch(() => {})
    return result
  }, [t])

  // A change of the file by someone else (another tab, the assistant) is read
  // by useWellKnown; with nothing of ours on its way the overlay must be gone.
  useEffect(() => {
    if (pending.current === 0 && overlayRef.current) setBoth(null)
  }, [wk.doc])

  return { doc, commit, saving: overlay !== null }
}
