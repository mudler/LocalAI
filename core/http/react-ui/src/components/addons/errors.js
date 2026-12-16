// The reason the server gave for a refusal, as sent. AddonsError falls back to
// the kind when the body had no message, and that is not a reason.
function serverReason(error) {
  const m = error && typeof error.message === 'string' ? error.message.trim() : ''
  return m && m !== error.kind ? m : ''
}

// The cause of a failed install or upgrade of an add-on that needs a newer LocalAI.
const NEEDS_NEWER_HOST = 'needs_newer_host'
// A refusal of a change to an add-on the server requires (a page that is out of date can still ask).
const REQUIRED = 'required_by_deployment'

// Refusals of a signed file that may not take the place of what is here, and
// of a move of uploaded data to a library.
const FILE_REFUSALS = {
  identity_changed: 'errors.identityChanged', incompatible_data_format: 'errors.incompatibleData',
  move_source_not_upload: 'move.errors.source', move_target_unverified: 'move.errors.target', move_other_addon: 'move.errors.addon',
  move_version_older: 'move.errors.older', move_other_publisher: 'move.errors.publisher',
}

// Only lifecycle refusal codes emitted by the owner get publisher wording.
export const PUBLISHER_REFUSALS = new Set([
  'publisher_unavailable', 'publisher_repository_scope', 'publisher_source_pin',
  'publisher_missing_transparency', 'publisher_repository_binding', 'publisher_unrecognized',
  'publisher_signer_mismatch', 'publisher_digest_mismatch', 'publisher_invalid_evidence',
  'publisher_policy_changed',
])

export function publisherRefusalWords(code, t) {
  return code === 'publisher_policy_changed' ? t('publisher.stale') : t(`publisher.refusals.${code}`)
}

const HOST_REFUSALS = new Set(['not_human_surface', 'locked_by_deployment', 'blocked_by_policy', 'revision_conflict', 'approval_stale', 'approval_required', 'unsigned_not_acknowledged', 'operation_unavailable'])

export function lockWords(reason, t) {
  if (reason === 'no_auth') return t('hostAccess.lockedNoAuth')
  if (reason === 'deployment') return t('hostAccess.locked')
  return t('hostAccess.errors.locked_by_deployment')
}

// The words for an install the owner refused because UI grants are locked. It
// says the install was not queued and why, from the structured reason only;
// an older server without a reason gets the neutral words of describeError.
export function describeInstallRefusal(error, t) {
  const details = error?.details || error
  if (error?.type === 'locked_by_deployment') {
    if (details?.lockedReason === 'no_auth') return t('hostAccess.errors.install_locked_no_auth')
    if (details?.lockedReason === 'deployment') return t('hostAccess.errors.install_locked_deployment')
  }
  return describeError(error, t)
}

// One message per kind of answer, the same on every page. The server's words
// are never shown as success and never hidden behind a generic "failed". A
// refusal (403 or 400) shows the server's own reason when the body has one,
// untranslated, and the generic text only when it has none.
export function describeError(error, t) {
  if (PUBLISHER_REFUSALS.has(error?.type)) return publisherRefusalWords(error.type, t)
  const kind = error && error.kind
  // HTTP exceptions wrap the wire error; a refused queue item carries it directly.
  const details = error?.details || error
  if (error?.type === 'locked_by_deployment') return lockWords(details.lockedReason, t)
  if (error?.type === 'blocked_by_policy' && typeof details.operation === 'string' && details.operation.trim()) {
    return t('hostAccess.cannotInstallBlocked', { ops: details.operation })
  }
  if (error?.type === 'operation_unavailable' && typeof details.operation === 'string' && details.operation.trim()) {
    return t('hostAccess.cannotInstallUnavailable', { ops: details.operation })
  }
  // The typed refusals of the host access routes have words of their own.
  if (error && error.type && HOST_REFUSALS.has(error.type)) return t(`hostAccess.errors.${error.type}`)
  if (error && error.type === NEEDS_NEWER_HOST) return t('errors.needsNewerHost')
  if (error && error.type === REQUIRED) return t('errors.requiredByDeployment')
  if (error && Object.hasOwn(FILE_REFUSALS, error.type || '')) return t(FILE_REFUSALS[error.type])
  switch (kind) {
    case 'auth': return t('errors.auth')
    case 'denied': return serverReason(error) || t('errors.denied')
    case 'operation_not_found': return t('errors.operationNotFound')
    case 'invalid': return serverReason(error) || t('errors.invalid')
    case 'unknown_outcome': return t('errors.unknownOutcome')
    case 'network': return t('errors.network')
    case 'busy': return t('errors.busy')
    default: return t('errors.unavailable')
  }
}

// The words for a host access preview that failed. A refusal says why, such
// as an add-on that needs a newer LocalAI, which a retry does not change; any
// other failure keeps the words that offer the retry.
export function describePreviewError(error, t) {
  if (error?.kind === 'denied') return describeError(error, t)
  return t('hostAccess.previewFailed')
}

// The words for the outcome of an action the user started. `completed` has
// none: the list on the page shows the new state.
export function describeOutcome(outcome, t, error) {
  // A failed install or upgrade of an add-on that needs a newer LocalAI says so.
  if (error && (PUBLISHER_REFUSALS.has(error.type) || HOST_REFUSALS.has(error.type) || error.type === NEEDS_NEWER_HOST || error.type === REQUIRED || Object.hasOwn(FILE_REFUSALS, error.type || ''))) return describeError(error, t)
  switch (outcome) {
    case 'completed': return ''
    case 'failed': return t('actions.failed')
    case 'unknown': return t('actions.unknown')
    case 'not_applied': return t('actions.notApplied')
    case 'blocked': return t('actions.blocked')
    default: return describeError(error && error.type ? error : { kind: outcome, message: error && error.message }, t)
  }
}
