// The entry of the Paperless add-on. Its page adds and edits Paperless
// connections through the core API, with the signed-in person's own session.
// It uses the host's React, router and i18n through the stand-ins of
// addons/internal/host-compat, like the Jellyfin add-on.
import { requireHost, setSdk } from '../../../internal/host-compat/src/runtime.js'

const NEEDS = ['ui.ConfirmDialog']

export async function createAddon(sdk) {
  requireHost(sdk, NEEDS)
  setSdk(sdk)
  const { createPaperless } = await import('./addon.jsx')
  return createPaperless(sdk)
}
