/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Button from '../ui/Button'
import Segmented from '../ui/Segmented'
import { useTheme } from '../../contexts/ThemeContext'
import { useAuth } from '../../context/AuthContext'
import { useWellKnown, wellKnownStore } from '../../hooks/useWellKnown'
import { PALETTE_IDS } from '../../utils/palette'
import { filesApi } from '../../utils/api'
import { background, backgroundStyle } from '../../utils/wellKnown'
import { pageMode } from '../wellknown/contrast'

// The "Look" part of the Customise panel: the Home background, the theme
// (light, dark, or the system's) and the colour palette, with a link to the
// full Appearance tab of the account settings. It reuses what the sidebar and
// that tab use: ThemeContext for what is on the page, and ui.json for what is
// kept (the same file and keys, so the two never disagree).
//
//   onChangeBackground()  opens the background picker. TODO: the background
//       card and sheet are built on their own branch (feat/home-background);
//       until Home passes this prop the row only shows the current background.
//   onNavigate()          called before the link moves to the settings, so the
//       panel can close

function systemTheme() {
  try { return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark' } catch { return 'dark' }
}

// Saves keys of ui.json from the version this tab read, once again on top of a
// newer file after a conflict. Returns an error or null; never throws.
async function saveUi(values) {
  try {
    let doc = await wellKnownStore.load('ui')
    for (let i = 0; i < 2; i++) {
      try {
        await wellKnownStore.save('ui', values, { version: doc?.version ?? 0 })
        return null
      } catch (e) {
        if (!e?.conflict) return e
        doc = e.current || await wellKnownStore.load('ui')
      }
    }
    return new Error('conflict')
  } catch (e) { return e }
}

export default function HomeCustomiseLook({ onChangeBackground, onNavigate, onError, defaultOpen = false }) {
  const { t } = useTranslation('home')
  const { t: tw } = useTranslation('workspace')
  const navigate = useNavigate()
  const { hasFeature } = useAuth()
  const { theme, setTheme, palette, setPalette } = useTheme()
  const ui = useWellKnown('ui', { enabled: hasFeature('chats') })
  const [open, setOpen] = useState(defaultOpen)
  const bodyId = useId()
  const kept = hasFeature('chats')
  const mode = kept && ui.doc?.data?.theme === 'system' ? 'system' : theme

  const bg = useMemo(() => background(ui.doc?.data, 'homeBackground'), [ui.doc])
  const art = useMemo(() => backgroundStyle(bg, (p) => filesApi.contentUrl(`/${p}`, true))?.art, [bg])

  const fail = (e) => { if (e) onError?.(tw('wellKnown.saveFailed')) }
  const pickMode = async (id) => {
    if (id === 'system') setTheme(systemTheme())
    else setTheme(id)
    if (kept) fail(await saveUi({ theme: id }))
  }
  const pickPalette = async (id) => {
    setPalette(id)
    if (kept) fail(await saveUi({ palette: id }))
  }
  const onKeys = (e) => {
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key]
    if (!step) return
    e.preventDefault()
    const next = PALETTE_IDS[(PALETTE_IDS.indexOf(palette) + step + PALETTE_IDS.length) % PALETTE_IDS.length]
    pickPalette(next)
    e.currentTarget.querySelector(`[data-palette-id="${next}"]`)?.focus()
  }
  const swatchMode = pageMode(theme)

  return (
    <section className="hc-look" data-testid="home-customise-look">
      <h3 className="hc-group hc-group--toggle">
        <button type="button" className="hc-disclose" aria-expanded={open} aria-controls={bodyId} onClick={() => setOpen(o => !o)} data-testid="home-customise-look-toggle">
          <span>{t('customise.look')}</span>
          <Icon name={open ? 'chevron-up' : 'chevron-down'} />
        </button>
      </h3>
      {open && (
        <div id={bodyId} className="hc-look__body">
          <div className="hc-row">
            <span className="hc-bgthumb" aria-hidden="true">{art && <span className="hc-bgthumb__art" style={art} />}</span>
            <div className="hc-row__text">
              <span className="hc-row__name">{t('customise.background')}</span>
              <span className="hc-row__sub">{bg ? (bg.video ? t('customise.bgVideo') : bg.image ? t('customise.bgImage') : t('customise.bgColour')) : t('customise.bgNone')}</span>
            </div>
            <button type="button" className="hc-link" onClick={onChangeBackground} disabled={!onChangeBackground} data-testid="home-customise-background">
              {t('customise.change')}
            </button>
          </div>
          <div className="hc-row hc-row--stack">
            <span className="hc-row__name" id="hc-theme-label">{t('customise.theme')}</span>
            <Segmented
              mode="radio" labelledBy="hc-theme-label" value={mode} onChange={pickMode} itemTestId="home-customise-theme-"
              options={[{ id: 'light', label: t('customise.themeLight') }, { id: 'dark', label: t('customise.themeDark') }, { id: 'system', label: t('customise.themeSystem') }]}
            />
          </div>
          <div className="hc-row hc-row--stack">
            <span className="hc-row__name" id="hc-palette-label">{t('customise.style')}</span>
            <div className="hc-swatches" role="radiogroup" aria-labelledby="hc-palette-label" onKeyDown={onKeys}>
              {PALETTE_IDS.map(p => (
                <button
                  key={p} type="button" role="radio" className="hc-swatch" data-swatch={p} data-swatch-mode={swatchMode} data-palette-id={p}
                  aria-checked={palette === p} tabIndex={palette === p ? 0 : -1}
                  aria-label={tw(`wellKnown.fields.ui.palette.options.${p}`)} title={tw(`wellKnown.fields.ui.palette.options.${p}`)}
                  onClick={() => pickPalette(p)} data-testid={`home-customise-palette-${p}`}
                >
                  {palette === p && <Icon name="check" />}
                </button>
              ))}
            </div>
          </div>
          <button
            type="button" className="hc-link" data-testid="home-customise-appearance"
            onClick={() => { onNavigate?.(); navigate('/app/account?tab=appearance') }}
          >
            {t('customise.appearanceLink')} <Icon name="arrow-right" />
          </button>
        </div>
      )}
    </section>
  )
}
