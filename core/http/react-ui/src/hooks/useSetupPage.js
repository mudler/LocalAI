import { useCallback, useEffect, useState } from 'react'
import { addonsApi } from '../utils/addonsClient'
import { localizedText, addonDisplayName } from '../components/addons/addonState'

// An owner that does not answer must not keep the first-run screen away.
const TIMEOUT_MS = 8000

// The setup page the server reports to an administrator, or null.
//
//   enabled  false: never asks, and the answer is "there is none". null: not
//            known yet whether to ask.
//
// An error is "there is none": the person can always use the app.
export function useSetupPage(enabled, language) {
  const [state, setState] = useState({ loaded: false, setup: null, name: '' })
  const refresh = useCallback(async () => {
    try {
      const out = await addonsApi.apps.read(AbortSignal.timeout(TIMEOUT_MS))
      const setup = out.setup || null
      const app = setup && out.apps.find(a => a.id === setup.addonId)
      const title = app ? localizedText(app, 'title', language) : ''
      setState({ loaded: true, setup, name: setup ? (title && title !== setup.addonId ? title : addonDisplayName(setup.addonId)) : '' })
    } catch {
      setState({ loaded: true, setup: null, name: '' })
    }
  }, [language])
  useEffect(() => { if (enabled) refresh() }, [enabled, refresh])
  return { ...state, checking: enabled === null || (enabled && !state.loaded), refresh }
}
