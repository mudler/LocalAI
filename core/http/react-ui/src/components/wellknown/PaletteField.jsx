/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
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
// in the mode the form shows. One tile is in the tab order; the arrow keys,
// Home and End move and pick, as in any radio group.
export default function PaletteField({ id, name, value, theme, label, describedBy, disabled, onChange }) {
  const { t } = useTranslation('workspace')
  const refs = useRef({})
  const mode = pageMode(theme)
  // A file without the key shows what the page shows.
  const current = value ? normalizePalette(value) : pagePalette()

  const onKeyDown = (e) => {
    const at = PALETTE_IDS.indexOf(current)
    const n = PALETTE_IDS.length
    let next
    if (e.key in KEYS) {
      const rtl = e.currentTarget.matches(':dir(rtl)') && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')
      next = (at + KEYS[e.key] * (rtl ? -1 : 1) + n) % n
    } else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = n - 1
    else return
    e.preventDefault()
    onChange(PALETTE_IDS[next])
    refs.current[PALETTE_IDS[next]]?.focus()
  }

  return (
    <div className="wk-pal" id={id} role="radiogroup" aria-label={label} aria-describedby={describedBy} data-testid={`wk-field-${name}-palette`}>
      {PALETTE_IDS.map((p) => (
        <button
          key={p} type="button" role="radio" aria-checked={current === p} tabIndex={current === p ? 0 : -1}
          ref={(el) => { refs.current[p] = el }} className="wk-pal__tile" disabled={disabled}
          data-testid={`wk-palette-${p}`} onClick={() => onChange(p)} onKeyDown={onKeyDown}
        >
          <Preview id={p} mode={mode} />
          <span className="wk-pal__name">
            <span>{t(`wellKnown.fields.ui.palette.options.${p}`)}</span>
            {current === p && <Icon name="check" className="wk-pal__check" />}
          </span>
        </button>
      ))}
    </div>
  )
}
