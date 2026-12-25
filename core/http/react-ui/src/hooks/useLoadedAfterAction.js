import { usePolling } from './usePolling'

// A load is queued, not done: the request answers as soon as the server took
// it, and a cold load of a large model takes long enough that the loaded list
// read right after the action is already stale. Keep reading it until the model
// shows up, so the page turns to "Running" and the button to "Stop" by itself.
export const LOADED_POLL_INTERVAL_MS = 3000
export const LOADED_POLL_WINDOW_MS = 120000

export function useLoadedAfterAction(id, loaded, refresh, actedAt) {
  // Every read hands back a new Set, so a poll re-renders the page and this
  // recomputes: the polling ends when the model appears or the window closes.
  const waiting = Boolean(id) && actedAt > 0 && !loaded.has(id) &&
    Date.now() - actedAt <= LOADED_POLL_WINDOW_MS
  usePolling(refresh, LOADED_POLL_INTERVAL_MS, { enabled: waiting, immediate: false })
}
