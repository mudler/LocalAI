import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import { brandingApi } from '../utils/api'
import i18n, { SUPPORTED_LANGUAGES, setAppName } from '../i18n'
import { THEMES } from '../theme/palettes'
import { DEFAULT_PALETTE } from '../utils/palette'
import { brandAccentCss } from '../utils/brandAccent'
import { readLastSeen, writeLastSeen } from '../utils/lastSeen'

// Bundled defaults — used when the backend hasn't applied an override (or
// when /api/branding is briefly unreachable on first load).
export const DEFAULT_BRANDING = {
  instanceName: 'LocalAI',
  instanceTagline: '',
  logoUrl: '/static/logo.png',
  logoHorizontalUrl: '/static/logo_horizontal.png',
  faviconUrl: '/favicon.svg',
  defaultLanguage: '',
  accentLight: '',
  accentDark: '',
}

// The name is the bundled one: only then is it safe to draw the brand colour
// on it, and to show the product mascot. An operator-set name or logo is
// never second-guessed.
export const isDefaultName = (name) => name === DEFAULT_BRANDING.instanceName
export const isDefaultBranding = (b) =>
  isDefaultName(b?.instanceName) && b?.logoUrl === DEFAULT_BRANDING.logoUrl

const BrandingContext = createContext(null)

// The branding of the last visit, so the first frame has the instance's own
// logo and name. Only the fields of DEFAULT_BRANDING, only strings.
function lastBranding() {
  const saved = readLastSeen('branding')
  if (!saved) return DEFAULT_BRANDING
  const out = { ...DEFAULT_BRANDING }
  for (const k of Object.keys(DEFAULT_BRANDING)) {
    if (typeof saved[k] === 'string' && (saved[k] || k === 'instanceTagline' || k === 'defaultLanguage' || k.startsWith('accent'))) out[k] = saved[k]
  }
  return out
}

// Reads /api/branding (public — works pre-auth so the login screen renders
// the configured branding) and exposes the resolved values plus a refresh()
// callback used by the Settings page after save/upload.
export function BrandingProvider({ children }) {
  const [branding, setBranding] = useState(lastBranding)
  const [loaded, setLoaded] = useState(false)

  const refresh = useCallback(async () => {
    try {
      const data = await brandingApi.get()
      const serverDefaultLang = (data?.default_language || '').trim()
      const fresh = {
        instanceName: data?.instance_name || DEFAULT_BRANDING.instanceName,
        instanceTagline: data?.instance_tagline || '',
        logoUrl: data?.logo_url || DEFAULT_BRANDING.logoUrl,
        logoHorizontalUrl: data?.logo_horizontal_url || DEFAULT_BRANDING.logoHorizontalUrl,
        faviconUrl: data?.favicon_url || DEFAULT_BRANDING.faviconUrl,
        defaultLanguage: serverDefaultLang,
        accentLight: data?.accent_light || '',
        accentDark: data?.accent_dark || '',
      }
      // The same answer keeps the same object: nothing draws again.
      setBranding((old) => (JSON.stringify(old) === JSON.stringify(fresh) ? old : fresh))
      writeLastSeen('branding', fresh)

      const hasExplicitChoice =
        Boolean(localStorage.getItem('localai-language')) ||
        new URLSearchParams(window.location.search).has('lng')
      if (
        serverDefaultLang &&
        !hasExplicitChoice &&
        SUPPORTED_LANGUAGES.some((l) => l.code === serverDefaultLang) &&
        i18n.language !== serverDefaultLang
      ) {
        i18n.changeLanguage(serverDefaultLang)
      }
    } catch (_e) {
      // /api/branding should always succeed (it's public and zero-side-effect).
      // If it doesn't, fall through to defaults so the UI still renders.
    } finally {
      setLoaded(true)
    }
  }, [])

  useEffect(() => { refresh() }, [refresh])

  // Drive document.title and the favicon link from branding state. Bust the
  // favicon cache by appending a query so changes show up without forcing a
  // hard reload — most browsers respect the URL change.
  useEffect(() => {
    if (!loaded) return
    document.title = branding.instanceName
    setAppName(branding.instanceName)
    const link = document.querySelector("link[rel='icon']") || document.querySelector("link[rel='shortcut icon']")
    if (link) {
      const href = branding.faviconUrl
      link.href = href.includes('?') ? href : `${href}?v=${Date.now()}`
    }
  }, [branding, loaded])

  // The accents go over the theme in one style element of their own, which
  // follows the light and dark switch through data-theme and the palette
  // through data-palette.
  useEffect(() => {
    const { [DEFAULT_PALETTE]: theme, ...others } = THEMES
    const css = brandAccentCss(branding.accentLight, branding.accentDark, theme, others)
    if (!css) return undefined
    const style = document.createElement('style')
    style.dataset.brandAccent = ''
    style.textContent = css
    document.head.appendChild(style)
    return () => style.remove()
  }, [branding.accentLight, branding.accentDark])

  const value = useMemo(() => ({ ...branding, loaded, refresh }), [branding, loaded, refresh])
  return (
    <BrandingContext.Provider value={value}>
      {children}
    </BrandingContext.Provider>
  )
}

export function useBranding() {
  const ctx = useContext(BrandingContext)
  if (!ctx) throw new Error('useBranding must be used within a BrandingProvider')
  return ctx
}
