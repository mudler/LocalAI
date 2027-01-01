import { readStored, writeStored } from './storage.js'
import { DEFAULT_PALETTE, isPalette, normalizePalette } from './palette.js'
import { isAddonThemeId, themesFromApps } from '../theme/addonThemes.js'

// The theme is kept in three places, each with one job:
//   ui.json `theme`            the choice itself, when the person may use that file
//   localai.theme:<account>    this browser's copy of the choice of one account
//   localai.theme              the theme last shown here, read before React runs
//                              (index.html) so a reload does not flash the other
// ui.json wins whenever it names a theme; the two browser keys only fill the
// first paint and the case where ui.json is not available.

const THEMES = ['dark', 'light']
export const isTheme = (v) => THEMES.includes(v)

// Older builds wrote the choice under this key, for everyone of the browser.
const LEGACY_KEY = 'localai-theme'

const accountName = (account) => (account ? `theme:${account}` : 'theme')

// The theme this browser holds for the account, or 'dark': dark is the
// identity of LocalAI, so an install looks like it before anyone has chosen.
// An account with no copy of its own starts from what was last shown here.
export function readTheme(account, storage) {
  const own = account ? readStored(accountName(account), [], storage) : null
  if (isTheme(own)) return own
  const shown = readStored('theme', [LEGACY_KEY], storage)
  return isTheme(shown) ? shown : 'dark'
}

export function writeTheme(account, theme, storage) {
  if (!isTheme(theme)) return
  if (account) writeStored(accountName(account), theme, storage)
  writeStored('theme', theme, storage)
}

export const themeStorageNames = (account) => ['theme', ...(account ? [accountName(account)] : [])]

// The palette is kept like the theme: in ui.json `palette`, in a browser copy
// per account, and in `localai.palette` for the first paint. A person without
// the chats feature has no ui.json, so the browser copy is their choice.
const paletteName = (account) => (account ? `palette:${account}` : 'palette')

export function readPalette(account, storage) {
  const own = account ? readStored(paletteName(account), [], storage) : null
  return normalizePalette(own ?? readStored('palette', [], storage) ?? DEFAULT_PALETTE)
}

export function writePalette(account, palette, storage) {
  if (!isPalette(palette)) return
  if (account) writeStored(paletteName(account), palette, storage)
  writeStored('palette', palette, storage)
}

export const paletteStorageNames = (account) => ['palette', ...(account ? [paletteName(account)] : [])]

// A theme add-on chosen in place of a bundled palette: ui.json `addonTheme`
// holds the add-on id, and this browser keeps a copy per account like the
// palette. The bundled palette stays what the page shows when the add-on is
// turned off or removed. An id that is not an add-on id reads as none.
const addonThemeName = (account) => (account ? `addon-theme:${account}` : 'addon-theme')

export function readAddonTheme(account, storage) {
  const own = account ? readStored(addonThemeName(account), [], storage) : null
  const v = own ?? readStored('addon-theme', [], storage)
  return isAddonThemeId(v) ? v : ''
}

export function writeAddonTheme(account, id, storage) {
  if (id !== '' && !isAddonThemeId(id)) return
  if (account) writeStored(addonThemeName(account), id, storage)
  writeStored('addon-theme', id, storage)
}

export const addonThemeStorageNames = (account) => ['addon-theme', ...(account ? [addonThemeName(account)] : [])]

// The add-on id of ui.json to apply, '' for none, or null when nothing is to
// be applied: only a value that differs from the one applied last counts, as
// for the theme and the palette. A key that is absent or not an id is left.
export function uiAddonThemeToApply(applied, uiValue) {
  if (uiValue !== '' && !isAddonThemeId(uiValue)) return null
  return uiValue === applied ? null : uiValue
}

// The themes of the last answer of the apps list, kept per account so the
// first paint after a reload shows the chosen theme before the list is read
// again. Only what the page needs is kept, and it is checked again on read.
const themeListName = (account) => (account ? `addon-themes:${account}` : 'addon-themes')

export function readAddonThemeList(account, storage) {
  try {
    const apps = JSON.parse(readStored(themeListName(account), [], storage) || '[]')
    return themesFromApps(apps)
  } catch { return [] }
}

export function writeAddonThemeList(account, list, storage) {
  const apps = list.map((t) => ({ id: t.id, enabled: true, version: t.version, theme: t.theme }))
  writeStored(themeListName(account), JSON.stringify(apps), storage)
}

// The palette to apply from ui.json, or null when nothing is to be applied,
// by the same rule as the theme. A name this build does not know means
// LocalAI.
export function uiPaletteToApply(applied, uiPalette) {
  if (typeof uiPalette !== 'string' || uiPalette === '') return null
  const palette = normalizePalette(uiPalette)
  return palette === applied ? null : palette
}

// The theme to apply from ui.json, or null when nothing is to be applied:
// only a theme that differs from the one applied last counts, so a pin, a
// start page, an accent or a density saved in the same file never moves the
// theme. `applied` is undefined before the first read.
export function uiThemeToApply(applied, uiTheme) {
  if (uiTheme !== 'dark' && uiTheme !== 'light' && uiTheme !== 'system') return null
  return uiTheme === applied ? null : uiTheme
}

const MAX_TRIES = 3
let chain = Promise.resolve()

// saveUiTheme writes `theme` into ui.json and no other key, from the version
// it read, and tries again on top of a newer document after a conflict (as a
// pin does). Saves run one after the other, so the last choice is the last
// write. A failure is returned, never thrown: the choice is still kept in the
// browser.
export function saveUiTheme(theme, store) {
  const run = async () => {
    let doc = await store.load('ui')
    for (let i = 0; i < MAX_TRIES; i++) {
      try {
        await store.save('ui', { theme }, { version: doc?.version ?? 0 })
        return null
      } catch (e) {
        if (!e?.conflict) return e
        doc = e.current
      }
    }
    return new Error('ui.json keeps changing')
  }
  chain = chain.then(run, run)
  return chain
}
