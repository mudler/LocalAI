import { useEffect, useRef } from 'react'
import { useTheme } from '../../contexts/ThemeContext'
import { useAuth } from '../../context/AuthContext'
import { useWellKnown } from '../../hooks/useWellKnown'
import { setChatStart } from '../../utils/lastModel'
import { defaultChoice } from '../../utils/defaults'
import { lookAttributes, lookOf, accentCheck, onAccentRole } from '../../utils/look'
import { pageMode, paletteOf } from './contrast'
import { uiThemeToApply, uiPaletteToApply, uiAddonThemeToApply } from '../../utils/theme'
import { themeRoles } from '../../theme/addonThemes'
import { normalizePalette } from '../../utils/palette'
import './wellKnown.css'
import './look.css'

function systemTheme() {
  try { return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark' } catch { return 'dark' }
}

const ACCENT_VARS = ['--dk-accent', '--dk-accent-text', '--dk-accent-wash', '--dk-on-accent']

// The Appearance tab holds the values of its unsaved form here, so that the
// check below, which runs again when the page changes theme or palette, uses
// the accent being edited and not the saved one.
export const appearanceDraft = { current: null }

// applyAccent sets the accent of ui.json on the page when it keeps the
// contrast of the theme mode in the palette, and takes it off otherwise: a faint accent would
// make links and buttons unreadable, so the theme's own accent shows instead.
// The page carries data-accent-ignored then, and the Appearance tab says why.
// It answers the check.
export function applyAccent(accent, mode, paletteId, addonTheme) {
  const root = document.documentElement
  const ok = typeof accent === 'string' && /^#[0-9a-fA-F]{6}$/.test(accent)
  // Under a theme add-on the accent is checked against its colours.
  const palette = addonTheme ? { ...paletteOf(mode, 'localai'), ...themeRoles(addonTheme, mode) } : paletteOf(mode, paletteId)
  const check = ok ? accentCheck(accent, palette) : null
  if (check?.ok) {
    root.style.setProperty('--dk-accent', accent)
    root.style.setProperty('--dk-accent-text', `color-mix(in srgb, ${accent} 78%, var(--dk-text))`)
    root.style.setProperty('--dk-accent-wash', `color-mix(in srgb, ${accent} 16%, transparent)`)
    root.style.setProperty('--dk-on-accent', `var(${onAccentRole(accent, palette)})`)
    root.removeAttribute('data-accent-ignored')
  } else {
    ACCENT_VARS.forEach(v => root.style.removeProperty(v))
    if (check) root.setAttribute('data-accent-ignored', accent)
    else root.removeAttribute('data-accent-ignored')
  }
  return check
}

// applyLook puts the look of ui.json on the page as data attributes; the
// tokens of each value are in look.css. A value outside its list is left off.
export function applyLook(ui) {
  const root = document.documentElement
  for (const [attr, value] of Object.entries(lookAttributes(lookOf(ui)))) {
    if (value) root.setAttribute(attr, value)
    else root.removeAttribute(attr)
  }
}

// applyAppearance puts the values of ui.json on the page: the palette, the
// theme, the accent colour, the density and the look. Keys that are absent
// leave the page as it is, so a missing file changes nothing.
export function applyAppearance(ui, setTheme, setPalette, setAddonTheme) {
  const v = ui || {}
  const root = document.documentElement
  if (v.theme === 'dark' || v.theme === 'light') setTheme?.(v.theme)
  if (v.theme === 'system') setTheme?.(systemTheme())
  const palette = v.palette ? normalizePalette(v.palette) : undefined
  if (palette) setPalette?.(palette)
  if (typeof v.addonTheme === 'string') setAddonTheme?.(v.addonTheme)
  applyAccent(v.accent, pageMode(v.theme), palette)
  if (v.density === 'compact') root.setAttribute('data-density', 'compact')
  else root.removeAttribute('data-density')
  applyLook(v)
}

// AppearanceSync applies the user's ui.json when the app starts and whenever
// the file changes, whoever changed it. The theme is applied only when the
// theme of the file differs from the one applied last, so a pin or any other
// save of the file never moves it; with 'system' it also follows the OS. The
// accent is checked again when the theme or the palette changes, since a
// colour that reads on one page may not on another. The palette follows the
// file by the same rule as the theme.
export default function AppearanceSync() {
  const { theme, setTheme, palette, setPalette, setAddonTheme, addonThemes, addonTheme } = useTheme()
  const { hasFeature } = useAuth()
  const on = !hasFeature || hasFeature('chats')
  const { doc } = useWellKnown('ui', { enabled: on })
  const { doc: defaults } = useWellKnown('defaults', { enabled: on })
  const applied = useRef(null)
  const appliedTheme = useRef(undefined)
  const appliedPalette = useRef(undefined)
  const appliedAddon = useRef(undefined)
  useEffect(() => {
    if (!doc || applied.current === doc.version) return
    applied.current = doc.version
    const change = uiThemeToApply(appliedTheme.current, doc.data?.theme)
    if (change) appliedTheme.current = change
    const colours = uiPaletteToApply(appliedPalette.current, doc.data?.palette)
    if (colours) appliedPalette.current = colours
    const addon = uiAddonThemeToApply(appliedAddon.current, doc.data?.addonTheme)
    if (addon !== null) appliedAddon.current = addon
    applyAppearance(doc.data, change ? setTheme : undefined, colours ? setPalette : undefined, addon !== null ? setAddonTheme : undefined)
  }, [doc, setTheme, setPalette, setAddonTheme])
  // With 'system' the page follows the OS setting while the file says so.
  const system = doc?.data?.theme === 'system'
  useEffect(() => {
    if (!system) return undefined
    let query
    try { query = window.matchMedia('(prefers-color-scheme: light)') } catch { return undefined }
    const follow = () => setTheme(systemTheme())
    query.addEventListener?.('change', follow)
    return () => query.removeEventListener?.('change', follow)
  }, [system, setTheme])
  // What a new chat starts with: the chat default of defaults.json (a model or
  // ask), or the older defaultModel of ui.json when that file has none.
  useEffect(() => {
    if (!doc || !defaults) return
    setChatStart(defaultChoice(defaults.data, doc.data, 'chat'))
  }, [doc, defaults])
  useEffect(() => {
    const ui = appearanceDraft.current || doc?.data
    if (ui) applyAccent(ui.accent, theme === 'light' ? 'light' : 'dark', palette, addonThemes?.find((a) => a.id === addonTheme)?.theme)
  }, [doc, theme, palette, addonThemes, addonTheme])
  return null
}
