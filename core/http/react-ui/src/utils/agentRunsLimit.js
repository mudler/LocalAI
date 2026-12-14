// The state of the Runs at once field of the agent editor.
//
//   value   the limit in the form: a whole number, 0 or undefined for no extra limit
//   saved   the limit as saved
//   server  the most the server allows, 0 when the host does not say
//
// state is one of
//   none     no extra limit
//   set      a limit within the server's
//   max      the limit is the most the server allows
//   over     the person chose more than the server allows (the save is refused)
//   lowered  the saved limit is above what the server allows now, and the person
//            has not changed it: the agent runs at most the server's number
export function runsFieldState({ value, saved, server }) {
  const n = Number.isInteger(value) && value > 0 ? value : 0
  const cap = server > 0 ? server : 0
  if (!n) return { limited: false, state: 'none' }
  if (cap && n > cap) return { limited: true, state: n === saved ? 'lowered' : 'over' }
  if (cap && n === cap) return { limited: true, state: 'max' }
  return { limited: true, state: 'set' }
}

// True when the limit the form holds is more than the server allows, so the
// server would refuse the save.
export function runsOverServer({ value, server }) {
  return server > 0 && Number.isInteger(value) && value > server
}
