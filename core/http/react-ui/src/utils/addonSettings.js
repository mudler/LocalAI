// Where the parts of an add-on's page live, as pure rules (no React), so the
// Add-ons list, the Settings page and the add-on page shell agree on one
// address for each.
//
// The page of an add-on is /app/addons/<id>, with its tabs in ?tab=. Its
// Settings tab holds its own settings section (its settings.sections
// contribution) and the host controls the apps list draws for it
// (ui.controls; see addons/hostControls.js), such as the network of the
// commands it runs.

export const ADDON_TABS = ['overview', 'setup', 'permissions', 'settings', 'updates']

const ADDON_ID = /^[a-z][a-z0-9-]{0,63}$/

export function addonHref(addonId, tab = 'overview', extra = {}) {
  const params = new URLSearchParams()
  if (tab && tab !== 'overview') params.set('tab', tab)
  for (const [key, value] of Object.entries(extra)) if (value) params.set(key, value)
  const query = params.toString()
  return `/app/addons/${encodeURIComponent(addonId)}${query ? `?${query}` : ''}`
}

export function addonSettingsAddress(addonId, section = '') {
  return addonHref(addonId, 'settings', { section })
}

// The old addresses of the details beside the list: ?detail=<id>[&view=settings]
// and the management link ?manage=<id>. They open the page of the add-on.
export function legacyDetailTarget(params, isAdmin) {
  const detail = params.get('detail') || ''
  if (ADDON_ID.test(detail)) {
    // An add-on asking for its setup on a host page (sdk.delegation.openSetup).
    if (params.get('setup') === '1') return addonHref(detail, 'setup', { setup: '1', role: params.get('role') || '' })
    return params.get('view') === 'settings' ? addonSettingsAddress(detail, params.get('section') || '') : addonHref(detail)
  }
  const manage = isAdmin ? params.get('manage') || '' : ''
  return ADDON_ID.test(manage) ? addonHref(manage, 'updates') : ''
}

// The tab to show of the ones this person has. A link to Settings by someone
// who has none (not an administrator, or the add-on has no server settings)
// meant their own choices.
export function resolveAddonTab(requested, available) {
  if (available.includes(requested)) return requested
  if (requested === 'settings' && available.includes('setup')) return 'setup'
  return 'overview'
}

// The section of the Settings tab to scroll to (the section query parameter),
// such as 'network' for the network-policy control.
export const NETWORK_SECTION = 'network'

// The old address of the network block of the Settings page. It opens the
// Settings tab of the add-on that draws the network-policy control now.
export const LEGACY_NETWORK_HASH = '#settings-egress'

// The old place of a section was the end of the Settings page, with the
// anchor ad-section-<addon>-<contribution>. An add-on id is lower case letters,
// digits and dashes, and so is a contribution id: the first part that names
// an add-on of the list wins, so "ad-section-web-tools-settings" finds "web"
// only when no "web-tools" add-on is listed.
export function legacySectionTarget(hash, addonIds = []) {
  const m = /^#?ad-section-([a-z0-9-]+)$/.exec(String(hash || ''))
  if (!m) return ''
  const rest = m[1]
  const ids = [...addonIds].sort((a, b) => b.length - a.length)
  const found = ids.find(id => rest === id || rest.startsWith(`${id}-`))
  if (found) return found
  // Not listed (yet): the id up to the last dash, the shape the host wrote.
  const cut = rest.lastIndexOf('-')
  return cut > 0 ? rest.slice(0, cut) : rest
}
