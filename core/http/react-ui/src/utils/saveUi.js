import { wellKnownStore } from '../hooks/useWellKnown'

// Saves keys of ui.json from the version this tab read, once again on top of a
// newer file after a conflict. Returns an error or null; never throws.
export async function saveUi(values) {
  try {
    let doc = await wellKnownStore.load('ui')
    for (let i = 0; i < 2; i++) {
      try {
        await wellKnownStore.save('ui', values, { version: doc?.version ?? 0 })
        return null
      } catch (e) {
        if (!e?.conflict) return e
        doc = e.current || await wellKnownStore.load('ui')
      }
    }
    return new Error('conflict')
  } catch (e) { return e }
}
