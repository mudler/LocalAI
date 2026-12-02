import { approvalState } from '../addons/approval.js'
import { validProposalId } from '../addons/slots.js'

// The rows of the list of changes that wait for the person (WaitingChanges):
// the pending proposals of GET /api/addons/proposals?state=pending that can
// still be decided (not expired, not blocked, with the digest to confirm).
export function waitingRows(list, now = Date.now()) {
  if (!Array.isArray(list)) return []
  return list.filter(p => p && validProposalId(p.id) && typeof p.addonId === 'string' && p.addonId !== '' &&
    approvalState(p, now).canDecide)
}

