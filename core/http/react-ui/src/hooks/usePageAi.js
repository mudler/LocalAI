import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createAiHost, normalizeGrants } from '../utils/pageAi'
import { allowAi, consentState, forgetAi } from '../utils/pageAiConsent'

const storage = () => { try { return window.localStorage } catch { return null } }

// The AI of one page in a view: the grants it declares, whether the person
// allowed this version, and the handler the frame calls.
//
//   pageKey   ownPageKey(name) or sharedPageKey(folder, name)
//   page      the page as the server answers it (grants, hash)
//   callPage  (frame, body, signal) => Response, the route of the page's AI calls
//   getFrame  () => {hash, token}: the version that runs and its visit token
//   confirm   (text) => Promise<boolean>: shows a message of the chat kind to
//             the person, as chat.send does; true once they pressed Send
//
// state: 'none' (no grants), 'ask' (never asked), 'changed' (the code changed
// since the person allowed it), 'allowed', or 'without' (the person chose to
// open the page without AI for this visit).
export function usePageAi({ pageKey, page, callPage, getFrame, confirm }) {
  const grants = useMemo(() => normalizeGrants(page?.grants), [page?.grants])
  const hash = page?.hash || ''
  const [version, setVersion] = useState(0)
  const [without, setWithout] = useState(false)
  useEffect(() => { setWithout(false) }, [pageKey])

  const stored = useMemo(() => consentState(storage(), pageKey, hash), [pageKey, hash, version]) // eslint-disable-line react-hooks/exhaustive-deps
  const state = grants.length === 0 ? 'none' : stored === 'allowed' ? 'allowed' : without ? 'without' : stored === 'changed' ? 'changed' : 'ask'

  const hashRef = useRef(hash)
  hashRef.current = hash
  const callRef = useRef(callPage)
  callRef.current = callPage
  const frameRef = useRef(getFrame)
  frameRef.current = getFrame
  const confirmRef = useRef(confirm)
  confirmRef.current = confirm

  const allow = useCallback(() => { allowAi(storage(), pageKey, hashRef.current); setWithout(false); setVersion((v) => v + 1) }, [pageKey])
  const openWithout = useCallback(() => setWithout(true), [])
  const forget = useCallback(() => { forgetAi(storage(), pageKey); setVersion((v) => v + 1) }, [pageKey])

  const allowed = state === 'allowed'
  const consentHash = allowed ? hash : ''
  // The same object while nothing changes, so the frame is not built again.
  const frameAi = useMemo(() => ({
    grants,
    allowed,
    host: createAiHost({
      grants,
      allowed,
      consentHash,
      currentHash: () => hashRef.current,
      confirm: (text) => (confirmRef.current ? confirmRef.current(text) : Promise.resolve(false)),
      transport: {
        page: (body, signal) => callRef.current({ hash: consentHash, token: frameRef.current?.()?.token || '' }, body, signal),
      },
    }),
  }), [grants, allowed, consentHash])

  return { grants, state, allow, openWithout, forget, frameAi }
}
