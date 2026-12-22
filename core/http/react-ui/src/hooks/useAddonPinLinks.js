import { useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigation } from '../context/NavigationContext'
import { useAddonRegistry } from '../addons/useAddonRegistry'
import { buildTiles, sidebarPinLinks } from '../utils/addonTiles'

// The sidebar entries of the pinned add-ons, in pin order. The apps come from
// the add-on registry, which the drawer feeds on every list read, so the
// entries follow it. A pin without an installed app has no entry. ready is
// false while the apps a pin needs are not read yet.
export function useAddonPinLinks(enabled = true) {
  const { i18n } = useTranslation('addons')
  const { status, builtin, effectiveIds } = useNavigation()
  const { apps, acquire } = useAddonRegistry()
  const needsApps = enabled && effectiveIds.some(id => !builtin.some(b => b.id === id))
  // Resolving an app pin needs the apps list once; the registry keeps it current.
  useEffect(() => (needsApps ? acquire() : undefined), [needsApps, acquire])

  const links = useMemo(
    () => (enabled ? sidebarPinLinks(effectiveIds, buildTiles(apps, builtin, { language: i18n.language })) : []),
    [enabled, effectiveIds, apps, builtin, i18n.language],
  )
  const ids = useMemo(() => links.map(l => l.id), [links])
  return { links, ids, ready: status === 'ready' && (!needsApps || apps.length > 0) }
}
