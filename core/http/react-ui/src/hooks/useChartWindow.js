import { useSearchParams } from 'react-router-dom'
import { windowOf } from '../utils/history'
import { useTelemetryHistory } from './useTelemetryHistory'

// The window of the charts of one machine, kept in the address, and its
// history. `hour` is the last hour the page reads anyway: the 1h window is it,
// and it says whether the server stores more.
export function useChartWindow(key, hour, { enabled = true } = {}) {
  const [params, setParams] = useSearchParams()
  const stored = hour?.stored !== false
  const window = stored ? windowOf(params.get('window')).id : '1h'
  const longer = useTelemetryHistory(key, { enabled: enabled && window !== '1h', window })
  const setWindow = next => setParams(current => {
    const out = new URLSearchParams(current)
    if (next === '1h') out.delete('window')
    else out.set('window', next)
    return out
  }, { replace: true })
  return { window, setWindow, stored, plotted: window === '1h' ? hour : longer }
}
