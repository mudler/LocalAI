// Only complete challenges can drive a decision. A peer can start a fresh
// session while the dialog for its old one is still open.
export function challenges(data) {
  if (!data?.enabled || !Array.isArray(data.peers)) return []
  return data.peers.filter(p => p.peer_id && p.session_id && Array.isArray(p.words)
    && p.words.length === 4 && p.words.every(word => typeof word === 'string' && word.trim()))
}

export function sameChallenge(a, b) {
  return a.peer_id === b.peer_id && a.session_id === b.session_id
    && a.words.every((word, i) => word === b.words[i])
}
