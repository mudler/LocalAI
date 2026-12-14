// A proposal of an add-on was decided in the host's approval frame (confirmed
// or cancelled). The chat that made the call reads its entries again: the
// server notes a confirmed change there, and the card of the change then draws
// it as applied instead of waiting.

export const PROPOSAL_SETTLED = 'localai:addon-proposal-settled'

export function announceProposalSettled(proposal, target = globalThis) {
  if (!proposal || typeof proposal.id !== 'string' || proposal.state === 'pending') return
  target.dispatchEvent?.(new CustomEvent(PROPOSAL_SETTLED, { detail: { id: proposal.id, state: String(proposal.state || '') } }))
}
