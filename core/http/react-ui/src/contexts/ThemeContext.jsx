import { createContext, useContext, useState, useEffect, useMemo, useCallback, useRef } from 'react'
import { AuthContext } from '../context/authState'
import { wellKnownStore } from '../hooks/useWellKnown'
import { onStored } from '../utils/storage'
import { isTheme, readTheme, writeTheme, saveUiTheme, themeStorageNames, readPalette, writePalette, paletteStorageNames,
  readAddonTheme, writeAddonTheme, addonThemeStorageNames, readAddonThemeList, writeAddonThemeList } from '../utils/theme'
import { isAddonThemeId, addonThemeSheet, themeRoles } from '../theme/addonThemes'
import { readAddonThemes } from '../theme/readAddonThemes'
import { apiUrl } from '../utils/basePath'
import { FEATURE_ADDONS } from '../utils/capabilities'
import { DEFAULT_PALETTE, isPalette } from '../utils/palette'
import { themeOf } from '../theme/palettes'

const ThemeContext = createContext()

// Cross-fade a change of colours where the View Transitions API exists. The
// change is made inside the transition callback, so the browser snapshots the
// old colours and fades to the new ones with no flash. Without the API, or
// when the person asks for less motion, the switch is instant.
function crossFade(change) {
  const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  if (typeof document.startViewTransition !== 'function' || reduce) {
    change()
    return
  }
  document.startViewTransition(change)
}

// The browser chrome of a phone takes the page colour. index.html names the
// two of LocalAI by the OS setting; another palette puts its own colour in
// both, and LocalAI puts them back.
function paintBrowserChrome(palette, theme, addon) {
  const mode = theme === 'light' ? 'light' : 'dark'
  // A theme add-on that defines this mode paints the chrome with its canvas.
  const addonCanvas = addon?.theme?.roles?.[mode] ? themeRoles(addon.theme, mode).canvas : null
  for (const meta of document.querySelectorAll('meta[name="theme-color"]')) {
    if (meta.dataset.localai === undefined) meta.dataset.localai = meta.content
    if (addonCanvas) meta.content = addonCanvas
    else meta.content = palette === DEFAULT_PALETTE ? meta.dataset.localai : themeOf(palette)[mode].canvas
  }
}

const STYLE_ID = 'localai-addon-theme'

// One style element holds the block of the theme in use and the swatches of
// every listed theme. The text comes from addonThemeSheet, which builds it
// from checked colours only.
function paintAddonSheet(css) {
  let el = document.getElementById(STYLE_ID)
  if (!css) { el?.remove(); return }
  if (!el) {
    el = document.createElement('style')
    el.id = STYLE_ID
    document.head.appendChild(el)
  }
  if (el.textContent !== css) el.textContent = css
}

// ThemeProvider sits below AuthProvider: the browser copy of the theme and the
// palette is kept per account (see utils/theme.js). `theme` is the one on the
// page; `setTheme` changes it for good, `previewTheme` only shows another one
// (the Appearance tab) and `previewTheme(null)` puts the real one back.
// `palette`, `setPalette` and `previewPalette` do the same for the colours.
export function ThemeProvider({ children }) {
  const auth = useContext(AuthContext)
  const account = auth?.user?.id || ''
  const canUseUi = !!auth && (!auth.hasFeature || auth.hasFeature('chats'))
  const read = (a) => ({ account: a, theme: readTheme(a), palette: readPalette(a), addon: readAddonTheme(a), themes: readAddonThemeList(a) })
  const [state, setState] = useState(() => read(account))
  const [preview, setPreview] = useState(null)
  const [palettePreview, setPalettePreview] = useState(null)
  // The account is known after the first paint: take its own copy, in the
  // same render, so the copy of the other account is never overwritten.
  if (state.account !== account) setState(read(account))
  const { theme, palette, addon, themes } = state.account === account ? state : read(account)
  const shown = preview || theme
  const shownPalette = palettePreview || palette
  // A theme add-on replaces the bundled palette only while it is installed,
  // turned on and valid: otherwise the palette shows, and the choice stays
  // so the theme comes back with the add-on.
  const [addonPreview, setAddonPreview] = useState(null)
  const wantedAddon = addonPreview !== null ? addonPreview : addon
  const shownAddon = themes.find((t) => t.id === wantedAddon) || null
  const setThemeState = useCallback((next) => setState((s) => (s.theme === next ? s : { ...s, theme: next })), [])

  const setPaletteState = useCallback((next) => setState((s) => (s.palette === next ? s : { ...s, palette: next })), [])

  const setAddonState = useCallback((next) => setState((s) => (s.addon === next ? s : { ...s, addon: next })), [])
  const setThemesState = useCallback((next) => setState((s) => (JSON.stringify(s.themes) === JSON.stringify(next) ? s : { ...s, themes: next })), [])

  useEffect(() => {
    const root = document.documentElement
    root.setAttribute('data-theme', shown)
    if (shownAddon) {
      // The theme is checked against the LocalAI colours, so it sits on them.
      root.setAttribute('data-palette', DEFAULT_PALETTE)
      root.setAttribute('data-addon-theme', shownAddon.id)
    } else {
      root.setAttribute('data-palette', shownPalette)
      root.removeAttribute('data-addon-theme')
    }
    paintBrowserChrome(shownPalette, shown, shownAddon)
  }, [shown, shownPalette, shownAddon])
  useEffect(() => { paintAddonSheet(addonThemeSheet(themes, shownAddon?.id)) }, [themes, shownAddon])
  useEffect(() => {
    writeTheme(state.account, state.theme)
    writePalette(state.account, state.palette)
    writeAddonTheme(state.account, state.addon)
    writeAddonThemeList(state.account, state.themes)
  }, [state])

  // The list of theme add-ons: read when the account is known, when the tab
  // comes back and when the Appearance tab opens, so an add-on that was
  // turned off or removed stops showing on the next read.
  const allowed = !!auth && (!auth.hasFeature || auth.hasFeature(FEATURE_ADDONS))
  const allowedRef = useRef(allowed)
  allowedRef.current = allowed
  const reading = useRef(null)
  const refreshAddonThemes = useCallback(async () => {
    if (!allowedRef.current) { setThemesState([]); return }
    reading.current?.abort()
    const ctl = new AbortController()
    reading.current = ctl
    // With add-ons off the apps route answers 503, so do not call it. An
    // unreadable /api/features counts as on.
    const on = await fetch(apiUrl('/api/features'), { signal: ctl.signal })
      .then((r) => r.json())
      .then((f) => f?.addons !== false)
      .catch(() => true)
    if (ctl.signal.aborted) return
    if (!on) { setThemesState([]); return }
    const out = await readAddonThemes({ url: apiUrl('/api/addons/apps'), signal: ctl.signal })
    if (ctl.signal.aborted || out.failed) return
    setThemesState(out.list)
  }, [setThemesState])
  // Only a settled session reads: while it loads, the copy of the last answer
  // stays on the page, and it is never replaced by an empty list.
  // Without authentication the status is 'anonymous' and the list is readable.
  const settled = !!auth && auth.status !== 'loading' && auth.status !== 'unreachable'
  useEffect(() => {
    if (!settled) return undefined
    refreshAddonThemes()
    const again = () => { if (!document.hidden) refreshAddonThemes() }
    document.addEventListener('visibilitychange', again)
    return () => { document.removeEventListener('visibilitychange', again); reading.current?.abort() }
  }, [settled, account, allowed, refreshAddonThemes])

  // Another tab changed the choice.
  useEffect(() => {
    const offs = themeStorageNames(account).map((name) => onStored(name, (v) => { if (isTheme(v)) setThemeState(v) }))
    offs.push(...paletteStorageNames(account).map((name) => onStored(name, (v) => { if (isPalette(v)) setPaletteState(v) })))
    offs.push(...addonThemeStorageNames(account).map((name) => onStored(name, (v) => { if (v === '' || isAddonThemeId(v)) setAddonState(v) })))
    return () => offs.forEach((off) => off())
  }, [account, setThemeState, setPaletteState, setAddonState])

  const setTheme = useCallback((next) => { if (isTheme(next)) setThemeState(next) }, [setThemeState])
  // A preview equal to the real theme is no preview: a later toggle must show.
  useEffect(() => { setPreview(null) }, [theme])
  const themeRef = useRef(theme)
  themeRef.current = theme
  const previewTheme = useCallback((next) => setPreview(isTheme(next) && next !== themeRef.current ? next : null), [])

  const setPalette = useCallback((next) => { if (isPalette(next)) setPaletteState(next) }, [setPaletteState])
  useEffect(() => { setPalettePreview(null) }, [palette])
  const paletteRef = useRef(palette)
  paletteRef.current = palette
  const shownPaletteRef = useRef(shownPalette)
  shownPaletteRef.current = shownPalette
  const shownAddonRef = useRef(shownAddon)
  shownAddonRef.current = shownAddon
  const previewPalette = useCallback((next) => {
    const wanted = isPalette(next) && next !== paletteRef.current ? next : null
    const showing = wanted || paletteRef.current
    if (showing === shownPaletteRef.current) {
      setPalettePreview(wanted)
      return
    }
    crossFade(() => {
      // Under a theme add-on the page sits on LocalAI; the effect above sets it.
      if (!shownAddonRef.current) document.documentElement.setAttribute('data-palette', showing)
      setPalettePreview(wanted)
    })
  }, [])

  const setAddonTheme = useCallback((next) => { if (next === '' || isAddonThemeId(next)) setAddonState(next) }, [setAddonState])
  useEffect(() => { setAddonPreview(null) }, [addon])
  const addonRef = useRef(addon)
  addonRef.current = addon
  // previewAddonTheme shows a theme add-on (or '' for none) without keeping
  // it, as previewPalette does; null puts the real choice back.
  const previewAddonTheme = useCallback((next) => {
    setAddonPreview(typeof next === 'string' && next !== addonRef.current ? next : null)
  }, [])

  // The toggle switches dark and light inside the palette. The choice goes to
  // ui.json when the person may use it, so a later save of that file (a pin)
  // cannot bring the old theme back.
  const canUseUiRef = useRef(canUseUi)
  canUseUiRef.current = canUseUi
  const toggleTheme = useCallback(() => {
    const next = theme === 'dark' ? 'light' : 'dark'
    if (canUseUiRef.current) saveUiTheme(next, wellKnownStore)
    crossFade(() => {
      document.documentElement.setAttribute('data-theme', next)
      setThemeState(next)
    })
  }, [theme, setThemeState])

  const value = useMemo(
    () => ({
      theme: shown, toggleTheme, setTheme, previewTheme, palette: shownPalette, setPalette, previewPalette,
      addonThemes: themes, addonTheme: shownAddon ? shownAddon.id : '', chosenAddonTheme: addon,
      setAddonTheme, previewAddonTheme, refreshAddonThemes,
    }),
    [shown, toggleTheme, setTheme, previewTheme, shownPalette, setPalette, previewPalette, themes, shownAddon, addon, setAddonTheme, previewAddonTheme, refreshAddonThemes],
  )
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
}

export function useTheme() {
  const context = useContext(ThemeContext)
  if (!context) {
    throw new Error('useTheme must be used within a ThemeProvider')
  }
  return context
}
