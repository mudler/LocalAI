// The add-ons installed from this tab whose "Set up" prompt still waits. It is
// kept for the tab's session, so it survives the install queue and a reload,
// and goes with "Later" or with a visit to Your setup. No React.

const KEY = 'localai_addon_setup_prompt'
export const SETUP_PROMPT_EVENT = 'localai:addon-setup-prompt'
const ID = /^[a-z][a-z0-9-]{0,63}$/
let memory = []

export function setupPrompts() {
  try {
    const stored = JSON.parse(sessionStorage.getItem(KEY) || '[]')
    return Array.isArray(stored) ? stored.filter(x => ID.test(x)) : []
  } catch {
    return memory
  }
}

function keep(ids) {
  memory = ids
  try { sessionStorage.setItem(KEY, JSON.stringify(ids)) } catch { /* this page remembers */ }
  globalThis.window?.dispatchEvent(new Event(SETUP_PROMPT_EVENT))
}

export function noteSetupPrompt(addonId) {
  if (ID.test(addonId || '')) keep([...new Set([...setupPrompts(), addonId])])
}

export function forgetSetupPrompt(addonId) {
  const ids = setupPrompts()
  if (ids.includes(addonId)) keep(ids.filter(x => x !== addonId))
}
