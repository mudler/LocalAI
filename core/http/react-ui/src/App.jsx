import { useState, useEffect, useRef, useContext, Suspense } from 'react'
import { RegistryContext } from './addons/registryContext'
import BackgroundLayer from './components/wellknown/BackgroundLayer'
import { Outlet, useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { LanPairingProvider } from './components/p2p/LanPairing'
import Sidebar from './components/Sidebar'
import { ToastContainer, useToast } from './components/Toast'
import { systemApi } from './utils/api'
import { useTheme } from './contexts/ThemeContext'
import { useBranding } from './contexts/BrandingContext'
import BrandName from './components/BrandName'
import { useAuth } from './context/AuthContext'
import RouteFallback from './components/RouteFallback'
import { hubs, hubOwnsPath, operateHub } from './components/hub/hubConfig'
import Icon from './components/Icon'
// eslint-disable-next-line no-unused-vars
import AppearanceSync from './components/wellknown/AppearanceSync'
import SoundSync from './components/wellknown/SoundSync'
// eslint-disable-next-line no-unused-vars
import SetupAfterApproval from './components/addons/SetupAfterApproval'
import { displayVersion } from './utils/version'
import { apiUrl } from './utils/basePath'
import { InboxProvider } from './contexts/InboxContext'
import { UpdatesProvider } from './contexts/UpdatesContext'
import { OperateSummaryProvider } from './contexts/OperateSummaryContext'
import { MobileInboxButton } from './components/inbox/InboxTriggers'
import { readSidebarCollapsed } from './utils/sidebarState'
import { ViewAsProvider } from './contexts/ViewAsContext'
import ViewAsBar from './components/viewas/ViewAsBar'
import { ViewAsNotice } from './components/viewas/parts'

// The page wrapper is keyed so its transition replays on navigation. Within a
// hub, collapse the key to the hub id so the layout (and its tab bar)
// persists across tab-to-tab nav instead of remounting and flashing — only
// the inner page swaps. Normal routes keep their per-path key.
//
// A model's own page (/app/models/<id>) is a child of the Models list, which
// stays mounted behind it so Back finds the list as it was. It shares the
// list's key for the same reason.
// The chat page fills the window and scrolls its own thread. Its sibling
// pages under /app/chats/ (connectors, conversion) are ordinary pages.
const CHAT_PAGE = /\/chats(\/(?!(skills|agents|triggers|connectors|conversion)\/?$)[^/]+)?\/?$/

function pageTransitionKey(pathname) {
  // A new chat and an open one are one page: starting or leaving a chat must
  // not mount it again.
  if (CHAT_PAGE.test(pathname)) return '/app/chats'
  for (const h of hubs) {
    if (hubOwnsPath(h, pathname)) return `hub:${h.id}`
  }
  if (/^\/app\/models(\/|$)/.test(pathname)) return '/app/models'
  return pathname
}

// Add-on code runs on more than its own page (slots, Home widgets), so the
// shell gives its notifications to the toasts once, for every page. It is a
// component of its own because the registry changes on every add-on list read,
// which must not render the whole shell again.
function AddonNotifier({ addToast }) {
  const setNotifier = useContext(RegistryContext)?.setNotifier
  useEffect(() => {
    setNotifier?.((kind, message) => addToast(message, kind))
  }, [setNotifier, addToast])
  return null
}

export default function App() {
  const [sidebarOpen, setSidebarOpen] = useState(false)
  // Read once; the Sidebar owns the stored value and announces changes.
  const [sidebarCollapsed, setSidebarCollapsed] = useState(readSidebarCollapsed)
  const { toasts, addToast, removeToast, dropToast } = useToast()
  const [version, setVersion] = useState('')
  // The server's feature switches, read once for the sidebar and the inbox.
  // {} when the answer failed, so a failed read does not hold the inbox off for ever.
  const [features, setFeatures] = useState(null)
  const location = useLocation()
  const navigate = useNavigate()
  const { theme, toggleTheme } = useTheme()
  const { authEnabled, user, isAdmin } = useAuth()
  const branding = useBranding()
  const { t } = useTranslation('nav')
  const hamburgerRef = useRef(null)
  const isChatRoute = CHAT_PAGE.test(location.pathname)
  // All chats shares the transcript's scrolling layout but uses the regular page background.
  const isTranscript = isChatRoute && !/\/chats\/all\/?$/.test(location.pathname)

  useEffect(() => {
    systemApi.version()
      .then(data => setVersion(displayVersion(typeof data === 'string' ? data : (data?.version || ''))))
      .catch(() => {})
  }, [])

  useEffect(() => {
    fetch(apiUrl('/api/features')).then(r => r.json()).then(f => setFeatures(f || {})).catch(() => setFeatures({}))
  }, [])

  useEffect(() => {
    const handler = (e) => setSidebarCollapsed(e.detail.collapsed)
    window.addEventListener('sidebar-collapse', handler)
    return () => window.removeEventListener('sidebar-collapse', handler)
  }, [])

  // Scroll to top on route change
  useEffect(() => {
    window.scrollTo(0, 0)
  }, [location.pathname])

  // Drawer polish: lock body scroll, close on Escape, return focus to the
  // hamburger when the drawer closes. Only engages when the drawer is open;
  // desktop and tablet rail mode are unaffected.
  useEffect(() => {
    if (!sidebarOpen) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e) => { if (e.key === 'Escape') setSidebarOpen(false) }
    window.addEventListener('keydown', onKey)
    return () => {
      document.body.style.overflow = prevOverflow
      window.removeEventListener('keydown', onKey)
      // Restore focus to the trigger so keyboard users land back where
      // they invoked the drawer from.
      hamburgerRef.current?.focus()
    }
  }, [sidebarOpen])

  // Reset scroll to the top on every route change. The default (non-chat)
  // layout uses the document as its scroll container, so without this a new
  // page opens at the previous page's scroll position - navigating a hub
  // rail from a scrolled page would land mid-view instead of at the top.
  useEffect(() => {
    window.scrollTo(0, 0)
  }, [location.pathname])

  const layoutClasses = [
    'app-layout',
    isChatRoute ? 'app-layout-chat' : '',
    sidebarCollapsed ? 'sidebar-is-collapsed' : '',
  ].filter(Boolean).join(' ')

  const showAvatar = authEnabled && user
  const accountLabel = user?.name || user?.email || t('account')
  const themeToggleLabel = theme === 'dark' ? t('switchToLightMode') : t('switchToDarkMode')

  // Updates sits above the inbox: the panel's footer shows the number of
  // updates and the way to the Updates page.
  return (
    <ViewAsProvider>
    <LanPairingProvider key={user?.id} adminId={authEnabled && isAdmin && user?.id}>
    <UpdatesProvider features={features}>
    <InboxProvider features={features}>
    {/* The Administration sidebar draws its counts from the summary, so the
        provider sits above it; it asks for nothing off an Administration page. */}
    <OperateSummaryProvider enabled={isAdmin && hubOwnsPath(operateHub, location.pathname)}>
      {/* "View as": above the whole shell, on every page. */}
      <ViewAsBar addToast={addToast} />
      <div className={layoutClasses}>
        <AppearanceSync />
        <SoundSync />
        <SetupAfterApproval enabled={isAdmin && Boolean(features) && features.addons !== false} />
        <Sidebar isOpen={sidebarOpen} onClose={() => setSidebarOpen(false)} features={features} />
        <main className="main-content" {...(sidebarOpen ? { 'aria-hidden': 'true', inert: '' } : {})}>
          {!isTranscript && !/^\/app\/?$/.test(location.pathname) && <BackgroundLayer bgKey="pageBackground" testId="page-bg" />}
          {/* Mobile header — primary actions reachable without opening the
              drawer. Hamburger is the only way to expand the nav on phones;
              theme toggle and account avatar are mirrored from the sidebar
              footer so they remain one tap away. */}
          <header className="mobile-header">
            <button
              ref={hamburgerRef}
              className="hamburger-btn"
              onClick={() => setSidebarOpen(true)}
              aria-label={t('openMenu')}
              aria-expanded={sidebarOpen}
              aria-controls="app-sidebar"
            >
              <Icon name="menu" />
            </button>
            <span className="mobile-title"><BrandName /></span>
            <div className="mobile-header-actions">
              <MobileInboxButton />
              <button
                type="button"
                className="mobile-header-btn"
                onClick={toggleTheme}
                aria-label={themeToggleLabel}
                title={themeToggleLabel}
              >
                <Icon name={theme === 'dark' ? 'sun' : 'moon'} />
              </button>
              {showAvatar && (
                <button
                  type="button"
                  className="mobile-header-btn mobile-header-avatar"
                  onClick={() => navigate('/app/account')}
                  aria-label={t('accountFor', { name: accountLabel })}
                  title={accountLabel}
                >
                  {user.avatarUrl ? (
                    <img src={user.avatarUrl} alt="" />
                  ) : (
                    <Icon name="user" />
                  )}
                </button>
              )}
            </div>
          </header>
          <div className="main-content-inner">
            <ViewAsNotice />
            <div className="page-transition" key={pageTransitionKey(location.pathname)}>
              {/* Per-route Suspense catches React.lazy chunk loads (router.jsx)
                  here, inside the App layout. Without it, suspension would bubble
                  up to main.jsx's outer boundary and unmount the sidebar/header
                  on every navigation. RouteFallback shows a delayed loader so the
                  content area isn't blank while a chunk arrives (hub pages get
                  their own boundary in HubLayout so the tab bar stays put). */}
              <Suspense fallback={<RouteFallback />}>
                <Outlet context={{ addToast, features }} />
              </Suspense>
            </div>
          </div>
          {!isChatRoute && (
            <footer className="app-footer">
              <div className="app-footer-inner">
                {version && (
                  <span className="app-footer-version">
                    {branding.instanceName} <span style={{ fontWeight: 500 }}>{version}</span>
                  </span>
                )}
                <div className="app-footer-links">
                  <a href="https://github.com/mudler/LocalAI" target="_blank" rel="noopener noreferrer">
                    <Icon name="github" /> {t('footer.github')}
                  </a>
                  <a href="https://localai.io" target="_blank" rel="noopener noreferrer">
                    <Icon name="book" /> {t('footer.documentation')}
                  </a>
                  <a href="https://mudler.pm" target="_blank" rel="noopener noreferrer">
                    <Icon name="user" /> {t('footer.author')}
                  </a>
                </div>
                <span className="app-footer-copyright">
                  &copy; 2023-2026 <a href="https://mudler.pm" target="_blank" rel="noopener noreferrer">Ettore Di Giacinto</a>
                </span>
              </div>
            </footer>
          )}
        </main>
        <AddonNotifier addToast={addToast} />
        {/* On a chat page the stack rises above the composer. */}
        <ToastContainer toasts={toasts} removeToast={removeToast} dropToast={dropToast} lift={isChatRoute} />
      </div>
    </OperateSummaryProvider>
    </InboxProvider>
    </UpdatesProvider>
    </LanPairingProvider>
    </ViewAsProvider>
  )
}
