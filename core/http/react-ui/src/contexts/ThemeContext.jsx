import { createContext, useContext, useState, useEffect, useMemo, useCallback, useRef } from 'react'
import { AuthContext } from '../context/authState'
import { wellKnownStore } from '../hooks/useWellKnown'
import { onStored } from '../utils/storage'
import { isTheme, readTheme, writeTheme, saveUiTheme, themeStorageNames, readPalette, writePalette, paletteStorageNames } from '../utils/theme'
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
function paintBrowserChrome(palette, theme) {
  const mode = theme === 'light' ? 'light' : 'dark'
  for (const meta of document.querySelectorAll('meta[name="theme-color"]')) {
    if (meta.dataset.localai === undefined) meta.dataset.localai = meta.content
    meta.content = palette === DEFAULT_PALETTE ? meta.dataset.localai : themeOf(palette)[mode].canvas
  }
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
  const read = (a) => ({ account: a, theme: readTheme(a), palette: readPalette(a) })
  const [state, setState] = useState(() => read(account))
  const [preview, setPreview] = useState(null)
  const [palettePreview, setPalettePreview] = useState(null)
  // The account is known after the first paint: take its own copy, in the
  // same render, so the copy of the other account is never overwritten.
  if (state.account !== account) setState(read(account))
  const { theme, palette } = state.account === account ? state : read(account)
  const shown = preview || theme
  const shownPalette = palettePreview || palette
  const setThemeState = useCallback((next) => setState((s) => (s.theme === next ? s : { ...s, theme: next })), [])

  const setPaletteState = useCallback((next) => setState((s) => (s.palette === next ? s : { ...s, palette: next })), [])

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', shown)
    document.documentElement.setAttribute('data-palette', shownPalette)
    paintBrowserChrome(shownPalette, shown)
  }, [shown, shownPalette])
  useEffect(() => {
    writeTheme(state.account, state.theme)
    writePalette(state.account, state.palette)
  }, [state])

  // Another tab changed the choice.
  useEffect(() => {
    const offs = themeStorageNames(account).map((name) => onStored(name, (v) => { if (isTheme(v)) setThemeState(v) }))
    offs.push(...paletteStorageNames(account).map((name) => onStored(name, (v) => { if (isPalette(v)) setPaletteState(v) })))
    return () => offs.forEach((off) => off())
  }, [account, setThemeState, setPaletteState])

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
  const previewPalette = useCallback((next) => {
    const wanted = isPalette(next) && next !== paletteRef.current ? next : null
    const showing = wanted || paletteRef.current
    if (showing === shownPaletteRef.current) {
      setPalettePreview(wanted)
      return
    }
    crossFade(() => {
      document.documentElement.setAttribute('data-palette', showing)
      setPalettePreview(wanted)
    })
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
    () => ({ theme: shown, toggleTheme, setTheme, previewTheme, palette: shownPalette, setPalette, previewPalette }),
    [shown, toggleTheme, setTheme, previewTheme, shownPalette, setPalette, previewPalette],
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
