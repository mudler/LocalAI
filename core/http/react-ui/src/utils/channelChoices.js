// The caller supplies only approved channels. Labels may change or repeat,
// so a stored destination can match only by its exact ID.
export function channelChoices(approved, selected) {
  const names = new Map()
  for (const { id, label } of approved) names.set(label || id, (names.get(label || id) || 0) + 1)
  const available = approved.map(({ id, label }) => {
    const name = label || id
    return { id, label: names.get(name) > 1 ? `${name} (${id})` : name, selected: selected.includes(id) }
  })
  const stale = selected.filter(id => !approved.some(c => c.id === id))
  return [...available, ...stale.map(id => ({ id, label: id, selected: true, unavailable: true }))]
}
