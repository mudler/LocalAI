import { Fragment, useState, useEffect, useRef } from 'react'
import { NavLink, useNavigate, useLocation } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import ThemeToggle from './ThemeToggle'
import LanguageSwitcher from './LanguageSwitcher'
import { useAuth } from '../context/AuthContext'
import { preloadRoute } from '../router'
import { hubs, operateHub, hubEntryPath, hubOwnsPath } from './hub/hubConfig'
import { topDestinations } from '../utils/destinations'
import { primaryActive, primaryDestinations, visiblePrimary, sidebarGroups, SIDEBAR_BOTTOM_IDS } from '../utils/navigationModel'
import { useNavigation } from '../context/NavigationContext'
import { useOperations } from '../hooks/useOperations'
import { useUpdates } from '../contexts/UpdatesContext'
import Icon from './Icon'
import AdminSidebar from './admin/AdminSidebar'
import './sidebar.css'
import { NavInboxEntry } from './inbox/InboxTriggers'
import AddonPinLink from './AddonPinLink'
import { useAddonPinLinks } from '../hooks/useAddonPinLinks'
import { useArrivals } from '../hooks/useArrivals'
import PagesPinnedLinks from './PagesPinnedLinks'
import SidebarChats from './SidebarChats'
import { usePages } from '../hooks/usePages'
import { useSharedPages } from '../hooks/useSharedPages'
import { usePinnedPages } from '../hooks/usePinnedPages'
import { useNewLabel } from './wellknown/useNewLabel'
import SidebarNavLink from './SidebarNavLinks'
import { useNavConfig, useNavLinks } from '../hooks/useNavConfig'
import { sections as navSections, drawnPins, entryLabel, placePins } from '../utils/nav'
import { useUiString } from './wellknown/Identity'
import WorkspaceSlot from './slots/WorkspaceSlot'
import { NavMark, NavLegend } from './viewas/parts'
import { useViewAs } from '../contexts/ViewAsContext'
import { followsNav } from '../utils/viewAsRoutes'
import { readSidebarCollapsed, writeSidebarCollapsed, readSidebarSections, writeSidebarSections } from '../utils/sidebarState'


// The sidebar has two layouts. The primary layout shows New chat and Home,
// then the Workspace and Build groups and the recent chats (SidebarChats), with
// Models, Notifications and Administration (the Operate hub) pinned at the
// bottom, above the footer row. Chats is not an entry: Home is where a chat
// starts. Pinned add-ons are entries of their own, after Add-ons. A nav.json
// replaces the groups with the user's own order.
// With the legacy switch on (features.addon_navigation === false) it shows the
// legacy entries of destinations.js, and Workspace. Operate is a single entry
// that opens a hub whose tab bar lives in hub/hubConfig.js (shared with
// HubLayout). The legacy entries are shared with the 404 page, which lists
// the same destinations.
const topItems = topDestinations

const sections = [
  // Items come from the hubs (hubConfig.js) and carry their own gating.
  { id: 'workspace', titleKey: 'sections.workspace', hubs: true },
]

function NavItem({ item, onClose, collapsed, active, badge, label: ownLabel }) {
  const { t } = useTranslation('nav')
  const label = ownLabel || t(item.labelKey)
  // Warm the route's lazy chunk before the user clicks. Touch fires ~150ms
  // before the synthetic click on mobile; mouseenter/focus cover desktop and
  // keyboard. The underlying import() is memoised so multiple triggers are free.
  const preload = () => preloadRoute(item.path)
  // The marker of a page that follows "View as".
  const { active: viewing } = useViewAs()
  return (
    <NavLink
      to={item.path}
      end={item.path === '/app'}
      className={({ isActive }) =>
        `nav-item ${(active ?? isActive) ? 'active' : ''}`
      }
      onClick={onClose}
      onMouseEnter={preload}
      onFocus={preload}
      onTouchStart={preload}
      title={collapsed ? label : undefined}
    >
      <Icon name={item.icon} className="nav-icon" aria-hidden="true" />
      <span className="nav-label">{label}</span>
      {viewing && followsNav(item.id) && <NavMark />}
      {badge}
    </NavLink>
  )
}

function loadSectionState() {
  // Tiers render expanded by default (the redesign favours showing the few
  // intent groups up front); users can still collapse any tier and the choice
  // is persisted. Stored values override the defaults so a saved collapse wins.
  const defaults = Object.fromEntries(sections.map(s => [s.id, true]))
  try {
    const stored = readSidebarSections()
    return stored ? { ...defaults, ...JSON.parse(stored) } : defaults
  } catch (_) {
    return defaults
  }
}

function saveSectionState(state) {
  writeSidebarSections(state)
}

// features is the answer of /api/features, read once by App (the inbox needs it
// too); null until it arrived.
export default function Sidebar({ isOpen, onClose, features: featuresProp, addToast }) {
  const { t } = useTranslation('nav')
  // The user's own text for a few entries (ui.json strings).
  const uiString = useUiString()
  const features = featuresProp || {}
  const [collapsed, setCollapsed] = useState(readSidebarCollapsed)
  const [openSections, setOpenSections] = useState(loadSectionState)
  const { isAdmin, authEnabled, user, logout, hasFeature } = useAuth()
  const { operations } = useOperations()
  const updates = useUpdates()
  const { builtin } = useNavigation()
  const navigate = useNavigate()
  const location = useLocation()
  const closeBtnRef = useRef(null)

  // Stay in sync with external collapse dispatches (e.g. the chat
  // page's focus mode). The collapse-toggle button still owns the
  // localStorage write — listeners only mirror state, otherwise an
  // outside dispatch would silently overwrite the user's preference.
  useEffect(() => {
    const handler = (e) => {
      const next = !!e.detail?.collapsed
      setCollapsed(prev => (prev === next ? prev : next))
    }
    window.addEventListener('sidebar-collapse', handler)
    return () => window.removeEventListener('sidebar-collapse', handler)
  }, [])

  // Move focus into the drawer when opened on mobile/tablet so keyboard
  // and screen-reader users land inside the dialog. Targeting the close
  // button avoids hijacking the visual focus to a nav item the user may
  // not have meant to activate.
  useEffect(() => {
    if (!isOpen) return
    const id = window.requestAnimationFrame(() => closeBtnRef.current?.focus())
    return () => window.cancelAnimationFrame(id)
  }, [isOpen])

  // Auto-expand section containing the active route
  useEffect(() => {
    for (const section of sections) {
      if (!section.items) continue
      const match = section.items.some(item => location.pathname.startsWith(item.path))
      if (match && !openSections[section.id]) {
        setOpenSections(prev => {
          const next = { ...prev, [section.id]: true }
          saveSectionState(next)
          return next
        })
      }
    }
  }, [location.pathname])

  const toggleCollapse = () => {
    // Side effects (persist + broadcast) live in the handler body, never inside
    // the setState updater: StrictMode double-invokes updaters in dev, and the
    // synchronous sidebar-collapse dispatch re-entered setState from the
    // listeners mid-update, so the toggle silently no-op'd in dev builds.
    const next = !collapsed
    writeSidebarCollapsed(next)
    setCollapsed(next)
    window.dispatchEvent(new CustomEvent('sidebar-collapse', { detail: { collapsed: next } }))
  }

  const toggleSection = (id) => {
    setOpenSections(prev => {
      const next = { ...prev, [id]: !prev[id] }
      saveSectionState(next)
      return next
    })
  }

  const filterItem = (item) => {
    if (item.adminOnly && !isAdmin) return false
    if (item.authOnly && !authEnabled) return false
    if (item.feature && features[item.feature] === false) return false
    if (item.feature && !hasFeature(item.feature)) return false
    return true
  }

  const visibleTopItems = topItems.filter(filterItem)
  // Shared shape for the hub gating helpers (hubConfig.js).
  const auth = { isAdmin, authEnabled, hasFeature, features }
  // The previous sidebar returns when the operator sets the legacy switch.
  const legacy = features.addon_navigation === false
  const hasBuiltin = builtin.length > 0
  // The Pages entry shows once the user has a page; the list is read only for
  // a user who may have pages at all.
  const pagesOn = !legacy && hasFeature('chats') && hasFeature('pages')
  const { pages } = usePages(pagesOn)
  // Pages of shared folders count too: they are reached from the Pages screen.
  const { pages: shared } = useSharedPages(pagesOn)
  const hasPages = pagesOn && (pages.length > 0 || shared.length > 0)
  const { pins } = usePinnedPages(hasPages)
  // A pinned page lights up its own link under Pages, not the Pages entry too.
  const pagesActive = (pathname) => {
    if (pathname === '/app/pages') return true
    const m = /^\/app\/pages\/([^/]+)/.exec(pathname)
    return Boolean(m) && !pins.includes(decodeURIComponent(m[1]))
  }
  // The one-time "New" label of the Pages entry, kept in user.json.
  const pagesNew = useNewLabel('pages', { enabled: hasPages, visiting: location.pathname.startsWith('/app/pages') })
  // On an Administration page the administrator's sidebar replaces this list.
  // Ownership ignores the gates so the swap does not wait for /api/features.
  const adminMode = isAdmin && hubOwnsPath(operateHub, location.pathname)
  const navAuth = { isAdmin, hasFeature, hasBuiltin, features, hasPages }
  const primary = visiblePrimary(primaryDestinations, navAuth)
  // nav.json: the order, names and hidden entries the user chose. With no file
  // (or an empty list) the sidebar below is the default one, as before.
  const { items: navItems } = useNavConfig(!legacy)
  const customNav = !legacy && navItems.length > 0
  const navLinks = useNavLinks(navItems, { pagesOn, enabled: customNav })
  const topEntries = [...visibleTopItems.filter(i => i.path === '/app'), ...primary]
  // The pinned add-ons: entries of their own. The server already left out the
  // ones this person may not see.
  const addonPins = useAddonPinLinks(!legacy && features.addons !== false)
  const pinById = new Map(addonPins.links.map(l => [l.id, l]))
  // An app pinned while the sidebar is on screen opens into its slot.
  const freshPins = useArrivals(addonPins.ids, { ready: addonPins.ready })
  const navSectionList = customNav
    ? navSections(navItems, { available: new Set(topEntries.map(i => i.id)), linkStatus: navLinks.status, pins: addonPins.ids })
    : null
  // The page of a pinned add-on lights its own entry, not the Add-ons one too.
  // A pin that nav.json hides has no entry, so its page lights Add-ons.
  const exclude = (navSectionList ? drawnPins(navSectionList) : addonPins.ids).map(id => pinById.get(id).to)

  // One badge, on the always-visible sidebar entry. The Operate tab bar only
  // exists while the user is on an Operate route, so badging a tab instead
  // would let the count disappear entirely.
  const chatsInSidebar = !legacy && hasFeature('chats') && features.chats !== false
  const newChatLabel = uiString('nav.newChat', t('newChat'))
  const collapseLabel = collapsed ? t('expandSidebar') : t('collapseSidebar')
  const collapseButton = (
    <button type="button" className="sidebar-collapse-btn" onClick={toggleCollapse} title={collapseLabel} aria-label={collapseLabel}>
      <Icon name={`chevron-${collapsed ? 'right' : 'left'}`} />
    </button>
  )

  const failedOps = operations.filter((op) => op.error).length
  const activeOps = operations.length

  // Workspace lists one entry per hub the viewer can use; its target is the
  // hub's overview.
  const hubEntry = (hub) => {
    const path = hubEntryPath(hub, auth)
    return path ? { path, icon: hub.icon, labelKey: hub.titleKey, hub } : null
  }
  // Administration is not part of Workspace: it is pinned at the bottom.
  const getVisibleSectionItems = (section) => {
    if (!section.hubs) return section.items.filter(filterItem)
    return hubs.filter(hub => hub.id !== operateHub.id).flatMap(hub => hubEntry(hub) ?? [])
  }
  const adminItem = hubEntry(operateHub)
  // One badge on the Operate entry. Precedence: failed operations (red), then
  // the updates that need a person (accent, red when one failed), then the
  // operations that are running. The shell-level UpdatesProvider counts them.
  const updateBadge = updates && updates.enabled ? updates.badge : null
  const operateBadge = failedOps > 0 ? (
    <span className="nav-badge nav-badge--error">{failedOps}</span>
  ) : updateBadge && updateBadge.count > 0 ? (
    <span
      className={`nav-badge${updateBadge.failed ? ' nav-badge--error' : ''}`}
      title={t('updatesBadge', { count: updateBadge.count })}
      data-testid="operate-updates-badge"
    >
      <span aria-hidden="true">{updateBadge.count}</span>
      <span className="sr-only">{t('updatesBadge', { count: updateBadge.count })}</span>
    </span>
  ) : activeOps > 0 ? (
    <span className="nav-badge">{activeOps}</span>
  ) : null

  // One entry of the primary layout, as the default order and nav.json draw it.
  const renderPin = (id, label) => (
    <AddonPinLink key={`addon:${id}`} link={pinById.get(id)} label={label} fresh={freshPins.get(id)} collapsed={collapsed} onClose={onClose} />
  )
  const renderTop = (item, label) => (
    <Fragment key={item.path}>
      <NavItem
        item={item} onClose={onClose} collapsed={collapsed}
        label={entryLabel(item.path === '/app' ? 'home' : item.id, label, key => uiString(key, ''))}
        active={legacy || item.path === '/app' ? undefined : item.pagesEntry ? pagesActive(location.pathname)
          : primaryActive(item.addonsEntry ? { ...item, exclude } : item, location.pathname)}
        badge={item.pagesEntry && pagesNew && !collapsed ? <span className="nav-new" data-testid="nav-pages-new">{t('new')}</span> : undefined}
      />
      {/* Pinned pages, in pin order, under the Pages entry. */}
      {item.pagesEntry && !collapsed && <PagesPinnedLinks pages={pages} onClose={onClose} />}
    </Fragment>
  )
  // Without a nav.json, Models sits with Notifications and Administration.
  const bottomEntries = legacy || navSectionList ? [] : topEntries.filter(i => SIDEBAR_BOTTOM_IDS.includes(i.id))

  return (
    <>
      {isOpen && <div className="sidebar-overlay" onClick={onClose} />}

      <aside
        id="app-sidebar"
        className={`sidebar ${isOpen ? 'open' : ''} ${collapsed ? 'collapsed' : ''}`}
        aria-label={t('primaryNavigation')}
      >
        {adminMode ? (
          <AdminSidebar auth={auth} collapsed={collapsed} onClose={onClose} closeBtnRef={closeBtnRef} collapseButton={collapseButton} />
        ) : (
          <>
        <div className="sidebar-header">
          {collapseButton}
          <button
            ref={closeBtnRef}
            className="sidebar-close-btn"
            onClick={onClose}
            aria-label={t('closeMenu')}
          >
            <Icon name="close" />
          </button>
        </div>

        {/* Navigation */}
        <nav className="sidebar-nav">
          {/* Top-level items */}
          {(() => {
            if (legacy) {
              return <div className="sidebar-section">{visibleTopItems.map(item => renderTop(item))}</div>
            }
            if (!navSectionList) {
              const grouped = new Set([...sidebarGroups.flatMap(g => g.ids), ...SIDEBAR_BOTTOM_IDS])
              return (
                <>
                  <div className="sidebar-section">
                    {topEntries.filter(i => !grouped.has(i.id)).map(item => renderTop(item))}
                  </div>
                  {sidebarGroups.map(group => {
                    // Pins take the place after Add-ons, also when the person
                    // has no Add-ons entry.
                    const entries = placePins(group.ids.map(id => ({ id })), addonPins.ids)
                      .map(row => (row.addon ? row : topEntries.find(i => i.id === row.id))).filter(Boolean)
                    if (entries.length === 0) return null
                    return (
                      <div key={group.id} className="sidebar-section" role="group" aria-label={t(group.labelKey)}>
                        <div className="sidebar-section-title" aria-hidden="true">{t(group.labelKey)}</div>
                        {entries.map(item => (item.addon ? renderPin(item.addon) : renderTop(item)))}
                      </div>
                    )
                  })}
                </>
              )
            }
            const byId = new Map(topEntries.map(i => [i.id, i]))
            return navSectionList.map(sec => (
              <div
                key={sec.key} className="sidebar-section" data-testid="nav-section"
                {...(sec.group ? { role: 'group', 'aria-label': sec.group } : {})}
              >
                {sec.group && <div className="sidebar-section-title" data-testid="nav-group">{sec.group}</div>}
                {sec.entries.map(e => e.kind === 'builtin'
                  ? renderTop(byId.get(e.id), e.label)
                  : e.kind === 'addon' ? renderPin(e.id, e.label) : (
                    <SidebarNavLink
                      key={e.key} item={e.item} collapsed={collapsed} onClose={onClose}
                      label={navLinks.title(e.item)} icon={navLinks.icon(e.item)}
                    />
                  ))}
              </div>
            ))
          })()}

          {/* Recent chats (with the New chat plus), and All chats. */}
          {chatsInSidebar && (
            <SidebarChats
              key={user?.id || 'local'} userId={user?.id}
              onClose={onClose} collapsed={collapsed} newChatLabel={newChatLabel} addToast={addToast}
            />
          )}
          {!collapsed && <NavLegend />}

          {/* Collapsible sections */}
          {(legacy ? sections : sections.filter(s => s.hubs)).map(section => {
            const visibleItems = getVisibleSectionItems(section)
            if (visibleItems.length === 0) return null

            const isSectionOpen = openSections[section.id]
            const showItems = isSectionOpen || collapsed
            const sectionTitle = t(section.titleKey)

            return (
              <div key={section.id} className="sidebar-section">
                <button
                  className={`sidebar-section-title sidebar-section-toggle ${isSectionOpen ? 'open' : ''}`}
                  onClick={() => toggleSection(section.id)}
                  title={collapsed ? sectionTitle : undefined}
                >
                  <span>{sectionTitle}</span>
                  <Icon name="chevron-right" className="sidebar-section-chevron" />
                </button>
                {showItems && (
                  <div className="sidebar-section-items">
                    {visibleItems.map(item => (
                      <NavItem
                        key={item.path}
                        item={item}
                        onClose={onClose}
                        collapsed={collapsed}
                        active={item.hub ? hubOwnsPath(item.hub, location.pathname, auth) : undefined}
                      />
                    ))}
                  </div>
                )}
              </div>
            )
          })}

        </nav>

        {bottomEntries.length > 0 && (
          <nav className="sidebar-nav sidebar-nav--pinned sidebar-nav--bottom" aria-label={t('items.models')}>
            {bottomEntries.map(item => renderTop(item))}
          </nav>
        )}

        {/* Notifications: pinned above Administration. It shows for an
            administrator and for anyone who has items (InboxContext). */}
        <NavInboxEntry collapsed={collapsed} onOpen={onClose} />

        {/* Administration: pinned above the footer so it stays in reach when the list scrolls. */}
        {adminItem && (
          <nav className="sidebar-nav sidebar-nav--pinned" aria-label={t('sections.operate')}>
            <NavItem
              item={adminItem}
              onClose={onClose}
              collapsed={collapsed}
              active={hubOwnsPath(adminItem.hub, location.pathname, auth)}
              badge={operateBadge}
            />
          </nav>
        )}

          </>
        )}

        {/* The sidebarFooter slot of ui.json: page tiles and tool buttons.
            A collapsed sidebar has no room for them. */}
        {!collapsed && !adminMode && <WorkspaceSlot name="sidebarFooter" />}

        {/* Footer */}
        <div className="sidebar-footer">
          {authEnabled && user && (
            <div className="sidebar-user" title={collapsed ? (user.name || user.email) : undefined}>
              <button
                className="sidebar-user-link"
                onClick={() => { navigate('/app/account'); onClose?.() }}
                onMouseEnter={() => preloadRoute('/app/account')}
                onFocus={() => preloadRoute('/app/account')}
                onTouchStart={() => preloadRoute('/app/account')}
                title={t('accountSettings')}
              >
                {user.avatarUrl ? (
                  <img src={user.avatarUrl} alt="" className="sidebar-user-avatar" />
                ) : (
                  <Icon name="user" className="sidebar-user-avatar-icon" />
                )}
                <span className="nav-label sidebar-user-name">{user.name || user.email}</span>
              </button>
              <button className="sidebar-logout-btn" onClick={logout} title={t('logout')}>
                <Icon name="log-out" />
              </button>
            </div>
          )}
          {!authEnabled && hasFeature('chats') && (
            <div className="sidebar-user">
              <button
                className="sidebar-user-link"
                data-testid="sidebar-your-settings"
                onClick={() => { navigate('/app/account'); onClose?.() }}
                onMouseEnter={() => preloadRoute('/app/account')}
                onFocus={() => preloadRoute('/app/account')}
                title={t('yourSettings')}
              >
                <Icon name="user-settings" className="sidebar-user-avatar-icon" />
                <span className="nav-label sidebar-user-name">{t('yourSettings')}</span>
              </button>
            </div>
          )}
          <LanguageSwitcher />
          <ThemeToggle />
        </div>
      </aside>
    </>
  )
}
