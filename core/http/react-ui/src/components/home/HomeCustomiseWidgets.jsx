/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Switch from '../ui/Switch'
import { usePages } from '../../hooks/usePages'
import { RegistryContext, EMPTY_LIST } from '../../addons/registryContext'
import { widgetDecl } from '../../addons/homeWidgets'
import { addonDisplayName, localizedText } from '../addons/addonState'
import { moveWidgetBy, moveWidgetTo, setWidgetHidden } from '../../utils/homeCustomise'

// The widget list of the Customise panel: one row per widget of home.json with
// a handle (drag it, or focus it and press the arrow keys), its name and kind,
// and a switch that shows or hides it. Changes go up through onChange, which
// takes a function from the widgets to the widgets.
//
//   rows      widgetRows(home)
//   onChange  (fn) a change of the list
export default function HomeCustomiseWidgets({ rows, onChange }) {
  const { t } = useTranslation('home')
  const { t: tw } = useTranslation('workspace')
  const pages = usePages(false).pages
  const registry = useContext(RegistryContext)
  const apps = registry?.apps || EMPTY_LIST
  const language = registry?.language || 'en'

  const addonOf = (r) => apps.find(a => a.id === r.addon)
  const nameOf = (r) => {
    if (r.title) return r.title
    if (r.type === 'page') return pages.find(p => p.name === r.page)?.title || r.page
    if (r.type === 'addon') return widgetDecl(addonOf(r), r.widget, language)?.title || localizedText(addonOf(r), 'title', language) || addonDisplayName(r.addon)
    return tw(`wellKnown.home.types.${r.type}`)
  }
  const kindOf = (r) => (r.type === 'addon'
    ? t('customise.kindAddon', { name: localizedText(addonOf(r), 'title', language) || addonDisplayName(r.addon) })
    : tw(`wellKnown.home.types.${r.type}`))

  const [drag, setDrag] = useState('')
  const [over, setOver] = useState('')
  const [said, setSaid] = useState('')
  const list = useRef(null)
  // After a move by key the handle keeps the focus; React moves the row, and
  // moving a focused node drops its focus.
  const refocus = useRef('')
  useLayoutEffect(() => {
    if (!refocus.current) return
    list.current?.querySelector(`[data-handle="${CSS.escape(refocus.current)}"]`)?.focus()
    refocus.current = ''
  })
  useEffect(() => { if (!said) return undefined; const id = setTimeout(() => setSaid(''), 3000); return () => clearTimeout(id) }, [said])

  const moveByKey = (e, r, i) => {
    if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
    e.preventDefault()
    const to = e.key === 'ArrowUp' ? i - 1 : i + 1
    if (to < 0 || to >= rows.length) return
    refocus.current = r.id
    onChange(w => moveWidgetBy(w, r.id, to - i))
    setSaid(t('customise.moved', { name: nameOf(r), position: to + 1, count: rows.length }))
  }

  if (rows.length === 0) return <p className="hc-empty">{t('customise.noWidgets')}</p>

  return (
    <>
      <p id="hc-move-hint" className="sr-only">{t('customise.moveHint')}</p>
      <span className="sr-only" role="status" aria-live="polite">{said}</span>
      <ul className="hc-widgets" ref={list} data-testid="home-customise-widgets">
        {rows.map((r, i) => {
          const name = nameOf(r)
          return (
            <li
              key={r.id}
              className="hc-w"
              data-over={over === r.id && drag !== r.id ? 'true' : undefined}
              data-dragging={drag === r.id ? 'true' : undefined}
              data-testid={`home-customise-widget-${r.id}`}
              draggable
              onDragStart={(e) => { setDrag(r.id); e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', r.id) }}
              onDragOver={(e) => { if (!drag) return; e.preventDefault(); setOver(r.id) }}
              onDragLeave={() => setOver(o => (o === r.id ? '' : o))}
              onDrop={(e) => { e.preventDefault(); if (drag && drag !== r.id) onChange(w => moveWidgetTo(w, drag, r.id)); setDrag(''); setOver('') }}
              onDragEnd={() => { setDrag(''); setOver('') }}
            >
              <button
                type="button" className="hc-handle" data-handle={r.id}
                aria-label={t('customise.move', { name })} aria-describedby="hc-move-hint"
                onKeyDown={(e) => moveByKey(e, r, i)}
              >
                <span className="hc-grip" aria-hidden="true" />
              </button>
              <span className="hc-w__name" id={`hc-w-${r.id}`}>{name}</span>
              <span className="hc-w__kind">{kindOf(r)}</span>
              <Switch
                checked={!r.hidden} labelledBy={`hc-w-${r.id}`}
                onChange={(on) => onChange(w => setWidgetHidden(w, r.id, !on))}
                testId={`home-customise-widget-${r.id}-switch`}
              />
            </li>
          )
        })}
      </ul>
    </>
  )
}
