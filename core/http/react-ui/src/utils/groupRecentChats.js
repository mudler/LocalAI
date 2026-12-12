// The order of the sidebar's recent chats: chats that are running come first,
// then the rest by last activity (updatedAt), most recent first. Chats with
// the same activity time (or none) fall back to age, newest created first.
// Returns a new array.
export function orderRecentChats(chats) {
  return [...(chats || [])].sort((a, b) =>
    Number(Boolean(b.running)) - Number(Boolean(a.running))
    || (b.updatedAt || 0) - (a.updatedAt || 0)
    || (b.createdAt || 0) - (a.createdAt || 0))
}

// Input is already ordered by orderRecentChats and capped by useRecentChats. A null list
// is not evidence of deletion: keep unresolved IDs distinct until it loads.
export function groupRecentChats(chats, projects) {
  const names = new Map(projects?.map(p => [p.id, p.name]))
  const groups = new Map()
  for (const chat of chats) {
    const id = chat.projectId && (!projects || names.has(chat.projectId)) ? chat.projectId : null
    if (!groups.has(id)) groups.set(id, { id, name: names.get(id), chats: [] })
    groups.get(id).chats.push(chat)
  }
  return [...groups.values()]
}
