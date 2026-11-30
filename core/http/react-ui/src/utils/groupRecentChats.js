// Input is already newest first and capped by useRecentChats. A null list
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
