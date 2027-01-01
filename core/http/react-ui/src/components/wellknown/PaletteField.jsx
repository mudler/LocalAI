/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { useTheme } from '../../contexts/ThemeContext'
import { ADDON_PREFIX, titleOf } from '../../theme/addonThemes'
import Icon from '../Icon'
import { PALETTE_IDS, normalizePalette } from '../../utils/palette'
import { pageMode, pagePalette } from './contrast'
import './palette.css'

// A small picture of the app in one palette: the sidebar, a title, two lines
// of text, a card with a button and the status colours. Its colours come from
// the swatch variables of packages/ui-kit/themes/palettes.css.
function Preview({ id, mode }) {
  return (
    <span className="wk-pal__view" data-swatch={id} data-swatch-mode={mode} aria-hidden="true">
      <span className="wk-pal__side">
        <span className="wk-pal__navrow wk-pal__navrow--on" />
        <span className="wk-pal__navrow" />
        <span className="wk-pal__navrow" />
      </span>
      <span className="wk-pal__main">
        <span className="wk-pal__title">Aa</span>
        <span className="wk-pal__line" />
        <span className="wk-pal__card">
          <span className="wk-pal__dot wk-pal__dot--ok" />
          <span className="wk-pal__dot wk-pal__dot--warn" />
          <span className="wk-pal__dot wk-pal__dot--error" />
          <span className="wk-pal__button" />
        </span>
      </span>
    </span>
  )
}

const KEYS = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }

// PaletteField picks the colour theme: a radio group of previews, each drawn
// in the mode the form shows, the bundled palettes first and then the theme
// add-ons that are installed and turned on. One tile is in the tab order; the
// arrow keys, Home and End move and pick, as in any radio group. A theme
// add-on is a value of its own (`addon:<id>`): picking one tells the form
// through onPickAddon and leaves the palette alone, which stays what shows
// when the add-on goes away.
export default function PaletteField({ id, name, value, addonTheme, theme, label, describedBy, disabled, onChange, onPickAddon }) {
  const { t, i18n } = useTranslation('workspace')
  const { addonThemes, refreshAddonThemes } = useTheme()
  const refs = useRef({})
  const mode = pageMode(theme)
  // The list is read again when the tab opens, so a theme that was turned off
  // meanwhile is not offered.
  useEffect(() => { refreshAddonThemes?.() }, [refreshAddonThemes])
  const themes = addonThemes || []
  const entries = [...PALETTE_IDS.map((p) => ({ key: p, addon: false })), ...themes.map((a) => ({ key: `${ADDON_PREFIX}${a.id}`, addon: true, theme: a }))]
  // A file without the key shows what the page shows.
  const currentPalette = value ? normalizePalette(value) : pagePalette()
  const current = addonTheme && themes.some((a) => a.id === addonTheme) ? `${ADDON_PREFIX}${addonTheme}` : currentPalette

  const pick = (entry) => {
    if (entry.addon) onPickAddon?.(entry.theme.id)
    else onChange(entry.key)
    refs.current[entry.key]?.focus()
  }
  const onKeyDown = (e) => {
    const at = Math.max(0, entries.findIndex((x) => x.key === current))
    const n = entries.length
    let next
    if (e.key in KEYS) {
      const rtl = e.currentTarget.matches(':dir(rtl)') && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')
      next = (at + KEYS[e.key] * (rtl ? -1 : 1) + n) % n
    } else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = n - 1
    else return
    e.preventDefault()
    pick(entries[next])
  }

  return (
    <div className="wk-pal" id={id} role="radiogroup" aria-label={label} aria-describedby={describedBy} data-testid={`wk-field-${name}-palette`}>
      {entries.map((entry) => (
        <button
          key={entry.key} type="button" role="radio" aria-checked={current === entry.key} tabIndex={current === entry.key ? 0 : -1}
          ref={(el) => { refs.current[entry.key] = el }} className="wk-pal__tile" disabled={disabled}
          data-testid={entry.addon ? `wk-palette-addon-${entry.theme.id}` : `wk-palette-${entry.key}`}
          onClick={() => pick(entry)} onKeyDown={onKeyDown}
        >
          <Preview id={entry.key} mode={mode} />
          <span className="wk-pal__name">
            <span>{entry.addon ? titleOf(entry.theme.theme, i18n.language) || entry.theme.id : t(`wellKnown.fields.ui.palette.options.${entry.key}`)}</span>
            {current === entry.key && <Icon name="check" className="wk-pal__check" />}
          </span>
        </button>
      ))}
    </div>
  )
}
