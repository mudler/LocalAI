// What the pages need to say about storage reclaim and an install. Nothing
// here decides what is removed or whether a download fits: the server answers
// that (POST /api/storage/reclaim with dry_run). Pure, so it runs in node.

// The bytes the server's own check before a download would count, or 0 when
// they are not known. Only a size that is the sum of the files counts: a size
// the gallery declares, or a guess from a repository listing, could warn about
// deletions that never happen.
export function knownDownloadSize(estimate) {
  return estimate?.sizeSource === 'files' && estimate.sizeBytes > 0 ? estimate.sizeBytes : 0
}

// The known download size of installing a gallery entry. `api` is modelsApi.
// An entry with variants installs the build the server selects, so that build
// is the one to size.
export async function galleryInstallSize(api, { name, variant, hasVariants, estimate }) {
  let build = variant
  if (!build && hasVariants) {
    build = (await api.variants(name))?.auto_selected
    if (!build) return 0
  }
  if ((!build || build === name) && estimate) return knownDownloadSize(estimate)
  return knownDownloadSize(await api.estimate(build || name))
}

// The size of one build of an online repository, from its file listing.
export function remoteInstallSize(listing, file) {
  const variant = (listing?.variants || []).find(v => v.file === file)
  return variant?.size_bytes > 0 ? variant.size_bytes : 0
}

// Whether a dry run has something a person must hear before installing.
export function planNeedsNotice(plan) {
  if (!plan?.enabled) return false
  return !plan.sufficient || plan.evict_total > 0
}

// The facts of a storage limit that stopped an install, from a job status, an
// operation or a 507 answer, in one shape. Null for any other failure.
export function storageLimitOf(source) {
  if (!source) return null
  const found = source.storage_limit || source.storageLimit
    || (source.status === 507 && source.body?.error?.type === 'storage_limit' ? source.body.error : null)
  if (!found?.category) return null
  return {
    category: found.category,
    needed: found.needed || 0,
    limit: found.limit || 0,
    kind: found.limit_kind || '',
    kept: found.kept_bytes || 0,
    shortfall: found.shortfall_bytes || 0,
    tooLarge: !!found.larger_than_limit,
  }
}

// Why the limit cannot be met, as the key of a sentence under
// models:reclaim.why, from what the server said. '' when it said nothing.
export function limitReason({ kind, kept, shortfall, limit, tooLarge }) {
  if (kind === 'free_space_after_reclaim') return 'noSpace'
  if (kind === 'disk_total') return 'diskTotal'
  if (!limit) return ''
  if (kind === 'max_size') {
    if (tooLarge) return 'tooLarge'
    if (kept) return 'kept'
    return shortfall ? 'over' : ''
  }
  return kind === 'min_free' && shortfall ? 'minFree' : ''
}

// The facts of a dry run that cannot meet its limits, in the same shape.
export function planLimit(plan) {
  return storageLimitOf({
    storage_limit: {
      category: plan.category,
      needed: plan.incoming_bytes,
      limit: plan.limit_bytes,
      limit_kind: plan.limit_kind,
      kept_bytes: plan.kept_bytes,
      shortfall_bytes: plan.shortfall_bytes,
      larger_than_limit: plan.larger_than_limit,
    },
  })
}

// When a model was last used, in milliseconds, or null when the server cannot
// say.
export function lastUsedAt(item) {
  const at = Date.parse(item?.last_used)
  return Number.isFinite(at) && at > 0 ? at : null
}

// Where one model stands, in a sentence. `t` is bound to the models strings.
export function reclaimStatus(item, { pinned, running }, t) {
  if (!item) return ''
  if (item.due_reason) return t('reclaim.detail.due', { position: item.position, reason: t(`reclaim.reason.${item.due_reason}`) })
  if (item.protected) return t(pinned ? 'reclaim.detail.pinned' : running ? 'reclaim.detail.loaded' : 'reclaim.detail.busy')
  if (item.position) return t('reclaim.detail.order', { position: item.position })
  return t(item.size_bytes > 0 ? 'reclaim.detail.noLimit' : 'reclaim.detail.noSpace')
}
