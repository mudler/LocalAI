// Client of the pin and built-in routes. The base and fetch are injected so a
// node test drives it without a browser.
async function readJson(response) {
  if (!response.ok) {
    const e = new Error(`request failed with ${response.status}`)
    e.status = response.status
    throw e
  }
  return response.json()
}

const onlyStrings = (v) => (Array.isArray(v) ? v.filter(x => typeof x === 'string') : [])

export function createPinsApi({ base, fetchImpl = (...a) => fetch(...a) }) {
  const init = (extra = {}) => ({ credentials: 'same-origin', ...extra })
  const read = async (path, signal) => onlyStrings(await readJson(await fetchImpl(base(path), init({ signal }))))
  const write = async (path, ids, signal) => onlyStrings(await readJson(await fetchImpl(base(path), init({
    method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(ids), signal,
  }))))
  return {
    listPins: (signal) => read('/api/addons/pins', signal),
    putPins: (ids, signal) => write('/api/addons/pins', ids, signal),
    listGlobal: (signal) => read('/api/addons/pins/global', signal),
    putGlobal: (ids, signal) => write('/api/addons/pins/global', ids, signal),
    listDismissed: (signal) => read('/api/addons/pins/dismissed', signal),
    putDismissed: (ids, signal) => write('/api/addons/pins/dismissed', ids, signal),
    async listBuiltin(signal) {
      const body = await readJson(await fetchImpl(base('/api/addons/builtin'), init({ signal })))
      return Array.isArray(body?.builtin) ? body.builtin : []
    },
  }
}
