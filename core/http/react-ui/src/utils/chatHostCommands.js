// Where the commands of a chat run: in the add-on that isolates them (the
// default), or, by an administrator's choice for this chat only, directly on
// this machine. Pure functions over GET /api/chats/{id}/host-commands, so the
// node unit tests cover them.

// What the Tools menu shows: the switch, or nothing. It is hidden until the
// view is loaded, and when no add-on that isolates commands serves the user
// (the built-in commands already run on this machine then, and there is
// nothing to choose). A person who may not choose still sees the row when the
// chat runs on this machine, so the label stays true.
export function hostCommandsMode(view) {
  if (!view || !view.loaded || !view.available) return 'hidden'
  return 'row'
}

// Whether the person may flip the switch now: the server allows it, or the
// chat already has it on and the person can only go back to the sandbox.
export const canToggle = (view) => Boolean(view?.allowed) || Boolean(view?.selected)

// The error key of a failed PUT, from the server's error type.
export function errorKey(err) {
  const type = err?.body?.error?.type || ''
  if (type === 'authorization_error' || err?.status === 403) return 'adminError'
  if (type === 'host_commands_off') return 'offError'
  if (type === 'host_commands_no_sandbox') return 'noSandboxError'
  if (type === 'host_commands_chat') return 'chatError'
  return ''
}

// The draft view of a new chat, from GET /api/chats/host-commands, with the
// choice the person made on the screen.
export function withDraftChoice(view, choice) {
  return { ...view, selected: Boolean(choice) && Boolean(view?.allowed), active: false, draft: true }
}

// Whether a new chat must be created with the choice on.
export const draftChoiceToSave = (view, choice) => Boolean(choice) && Boolean(view?.allowed) && Boolean(view?.available)
