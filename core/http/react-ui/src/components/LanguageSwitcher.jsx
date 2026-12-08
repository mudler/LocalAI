import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { SUPPORTED_LANGUAGES } from '../i18n'
import Icon from './Icon'

export default function LanguageSwitcher() {
  const { i18n, t } = useTranslation('nav')
  const [open, setOpen] = useState(false)
  const ref = useRef(null)
  const menuRef = useRef(null)
  // Where the menu stands on the screen. The sidebar scrolls and clips what
  // overflows it, so the menu is drawn on the page (a portal) and placed from
  // the button.
  const [place, setPlace] = useState(null)
  const current =
    SUPPORTED_LANGUAGES.find((l) => l.code === i18n.resolvedLanguage) ||
    SUPPORTED_LANGUAGES.find((l) => l.code === i18n.language) ||
    SUPPORTED_LANGUAGES[0]

  useEffect(() => {
    if (!open) return
    const onDoc = (e) => {
      if (ref.current?.contains(e.target) || menuRef.current?.contains(e.target)) return
      setOpen(false)
    }
    const onKey = (e) => {
      if (e.key === 'Escape') setOpen(false)
    }
    const onResize = () => setOpen(false)
    document.addEventListener('mousedown', onDoc)
    document.addEventListener('keydown', onKey)
    window.addEventListener('resize', onResize)
    return () => {
      document.removeEventListener('mousedown', onDoc)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', onResize)
    }
  }, [open])

  useLayoutEffect(() => {
    if (!open || !ref.current) { setPlace(null); return }
    const r = ref.current.getBoundingClientRect()
    const rail = !!ref.current.closest('.sidebar.collapsed') && window.innerWidth >= 640
    const margin = 8
    const width = Math.min(220, window.innerWidth - 2 * margin)
    // In the icon rail the menu opens beside the button, else above it.
    setPlace(rail
      ? { left: r.right + margin, bottom: Math.max(margin, window.innerHeight - r.bottom), width }
      : {
        left: Math.max(margin, Math.min(r.left, window.innerWidth - width - margin)),
        bottom: window.innerHeight - r.top + margin,
        width,
      })
  }, [open])

  const select = (code) => {
    try {
      localStorage.setItem('localai-language', code)
    } catch (_e) {
      // ignore storage errors in restricted contexts
    }
    i18n.changeLanguage(code)
    setOpen(false)
  }

  const label = t('changeLanguage', { defaultValue: 'Change language' })

  return (
    <div className="language-switcher" ref={ref}>
      <button
        type="button"
        className="theme-toggle language-switcher-trigger"
        onClick={() => setOpen((o) => !o)}
        title={label}
        aria-label={label}
        aria-haspopup="listbox"
        aria-expanded={open}
      >
        <Icon name="globe" />
        <span className="language-switcher-code">{current.flag}</span>
      </button>
      {open && place && createPortal(
        <ul ref={menuRef} className="language-switcher-menu" role="listbox" aria-label={label} style={place}>
          {SUPPORTED_LANGUAGES.map((l) => (
            <li key={l.code}>
              <button
                type="button"
                role="option"
                aria-selected={l.code === current.code}
                className={`language-switcher-option ${l.code === current.code ? 'active' : ''}`}
                onClick={() => select(l.code)}
              >
                <span className="language-switcher-flag">{l.flag}</span>
                <span className="language-switcher-name">{l.name}</span>
                {l.code === current.code && (
                  <Icon name="check" className="language-switcher-check" />
                )}
              </button>
            </li>
          ))}
        </ul>,
        document.body,
      )}
    </div>
  )
}
