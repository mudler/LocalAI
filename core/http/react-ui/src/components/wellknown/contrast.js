import { accentCheck, themePalette } from '../../utils/look'
import { themeOf } from '../../theme/palettes'
import { normalizePalette } from '../../utils/palette'

function systemMode() {
  try { return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark' } catch { return 'dark' }
}

// pageMode is the mode (light or dark) the page shows for a theme value of
// ui.json: the one it names, the device's for system, or the one on the page
// when the file names none.
export function pageMode(theme) {
  if (theme === 'dark' || theme === 'light') return theme
  if (theme === 'system') return systemMode()
  try { return document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark' } catch { return 'dark' }
}

// pagePalette is the id of the palette on the page.
export function pagePalette() {
  try { return normalizePalette(document.documentElement.getAttribute('data-palette')) } catch { return normalizePalette() }
}

// paletteOf is the colours of a palette (by default the page's) for a mode.
export const paletteOf = (mode, palette) => themePalette(themeOf(palette || pagePalette()), mode)

// accentContrast checks an accent against the page of the mode a theme value
// gives, in the palette named (by default the page's): {ok, ratio, mode}, or
// null when there is no accent to check.
export function accentContrast(accent, theme, palette) {
  if (typeof accent !== 'string' || !/^#[0-9a-fA-F]{6}$/.test(accent)) return null
  const mode = pageMode(theme)
  return { ...accentCheck(accent, paletteOf(mode, palette)), mode }
}
