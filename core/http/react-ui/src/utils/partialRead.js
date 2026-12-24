// Whether a ranged read returned only a part of the file. A server that
// ignores Range answers 200 with the whole file; 206 with a length it does not
// say counts as a part, because saving a part back would drop the rest.
export function isPartialRead(status, contentRange) {
  if (status !== 206) return false
  const m = /^bytes (\d+)-(\d+)\/(\d+)$/.exec(contentRange || '')
  if (!m) return true
  return Number(m[1]) > 0 || Number(m[2]) + 1 < Number(m[3])
}

// The most of a memory file that an editor reads. A longer file is shown but
// not edited.
export const MEMORY_EDIT_LIMIT = 1024 * 1024
