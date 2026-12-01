/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Popover from '../Popover'
import { Button } from '../ui'

// The parts of the one toolbar row of the Models ledger (Explore and
// Installed): a Filters button with a count, the context length behind a
// button, the removable chips of the filters in force, the row density as one
// button, and the list of keyboard shortcuts. Each is small; the page decides
// which it has.

// FiltersControl is the Filters button and what it opens: a popover on a desk,
// a bottom sheet on a phone. `children` is the body; the head names it and the
// foot clears or closes it.
//
//   count     the filters in force, drawn on the button
//   phone     true below the phone breakpoint: the sheet instead of the popover
//   onClear   resets every filter in the body
export function FiltersControl({ count = 0, phone = false, onClear, children, testId = 'models-filters-button' }) {
  const { t } = useTranslation('models')
  const triggerRef = useRef(null)
  const sheetRef = useRef(null)
  const [open, setOpen] = useState(false)
  const bodyId = useId()
  const titleId = useId()
  useEffect(() => { if (open && phone) sheetRef.current?.focus() }, [open, phone])
  const close = () => {
    setOpen(false)
    triggerRef.current?.focus({ preventScroll: true })
  }
  const label = count > 0 ? t('toolbar.filtersAria', { count }) : t('filters.sheetTitle')

  const content = (
    <>
      <div className="models-filter-pop__head">
        <h2 className="models-filter-pop__title" id={titleId}>{t('filters.sheetTitle')}</h2>
      </div>
      <div className="models-filter-pop__body" data-testid="models-filters-panel">{children}</div>
      <div className="models-filter-pop__foot">
        <Button variant="ghost" size="sm" onClick={onClear} disabled={count === 0} data-testid="models-filters-clear">
          {t('toolbar.clearAll')}
        </Button>
        <Button variant="primary" size="sm" onClick={close} data-testid="models-filters-done">{t('toolbar.done')}</Button>
      </div>
    </>
  )

  return (
    <>
      <Button
        ref={triggerRef}
        icon="filter"
        className="models-filters-btn"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? bodyId : undefined}
        aria-label={phone ? label : undefined}
        data-testid={testId}
        onClick={() => setOpen(v => !v)}
      >
        {!phone && t('filters.sheetTitle')}
        {count > 0 && <span className="ui-seg__count models-filters-btn__n" aria-hidden={phone ? 'true' : undefined} data-testid="models-filters-count">{count}</span>}
      </Button>
      {phone ? open && (
        <>
          <div className="models-filters__scrim" aria-hidden="true" onClick={close} />
          <div
            id={bodyId}
            ref={sheetRef}
            className="models-filter-sheet"
            role="dialog"
            aria-modal="true"
            aria-labelledby={titleId}
            tabIndex={-1}
            onKeyDown={e => { if (e.key === 'Escape') { e.stopPropagation(); close() } }}
          >
            {content}
          </div>
        </>
      ) : (
        <Popover anchor={triggerRef} open={open} onClose={() => setOpen(false)} ariaLabel={t('filters.sheetTitle')} className="models-filter-pop" align="end" id={bodyId}>
          {content}
        </Popover>
      )}
    </>
  )
}

// The filled part of the slider, as a custom property the kit's range reads.
function rangeStyle(index, steps) {
  return { '--dk-fill': `${(index / (steps - 1)) * 100}%` }
}

// ContextSlider is the context length as a range over a few steps. The raw
// value is an index, so it announces the size instead.
export function ContextSlider({ index, labels, onChange, inline = false }) {
  const { t } = useTranslation('models')
  const label = labels[index]
  return (
    <div className={`models-filters__context${inline ? ' models-filters__context--inline' : ''}`}>
      <label htmlFor="models-context-size">{t('filters.contextSize')}</label>
      <div className="dk-range-wrap">
        <input
          id="models-context-size"
          className="dk-range"
          type="range"
          min={0}
          max={labels.length - 1}
          value={index}
          style={rangeStyle(index, labels.length)}
          aria-valuetext={label}
          onChange={(e) => onChange(Number(e.target.value))}
        />
        <output className="dk-range-value models-filters__context-value" htmlFor="models-context-size">{label}</output>
      </div>
    </div>
  )
}

// ContextControl is "Context 8K" as a button, with the slider in a popover.
// The size is what every fit and size estimate on the page is computed at, so
// the popover says so, with the basis of the fit under it.
export function ContextControl({ index, labels, onChange, basis }) {
  const { t } = useTranslation('models')
  const triggerRef = useRef(null)
  const [open, setOpen] = useState(false)
  const popId = useId()
  return (
    <>
      <Button
        ref={triggerRef}
        iconEnd="chevron-down"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? popId : undefined}
        data-testid="models-context-button"
        onClick={() => setOpen(v => !v)}
      >
        {t('toolbar.contextButton', { size: labels[index] })}
      </Button>
      <Popover anchor={triggerRef} open={open} onClose={() => setOpen(false)} ariaLabel={t('toolbar.contextTitle')} className="models-context-pop" align="end" id={popId}>
        <div className="models-context-pop__body">
          <ContextSlider index={index} labels={labels} onChange={onChange} />
          <p className="models-context-pop__help">{t('toolbar.contextHelp')}</p>
          {basis && <p className="models-context-pop__help">{basis}</p>}
        </div>
      </Popover>
    </>
  )
}

// ActiveFilters is the line under the toolbar: a removable chip for each
// filter in force and Clear on the left (or the row count when none is), the
// basis of the fit on the right.
//
//   chips   [{ key, label, onRemove }]
//   lead    what the left side says when no filter is in force
//   basis   { short, full } the fit basis, or null
export function ActiveFilters({ chips = [], onClear, lead, basis }) {
  const { t } = useTranslation('models')
  if (chips.length === 0 && !lead && !basis) return null
  return (
    <div className="models-active" data-testid="models-active-filters">
      <div className="models-active__chips">
        {chips.length > 0 ? (
          <>
            <span className="dk-sr-only">{t('toolbar.activeLabel')}</span>
            {chips.map(c => (
              <button
                key={c.key}
                type="button"
                className="dk-chip models-active__chip"
                aria-label={t('toolbar.remove', { name: c.label })}
                data-testid={`active-filter-${c.key}`}
                onClick={c.onRemove}
              >
                <span>{c.label}</span>
                <Icon name="close" className="models-active__x" />
              </button>
            ))}
            <Button variant="ghost" size="sm" onClick={onClear} data-testid="models-active-clear">{t('toolbar.clear')}</Button>
          </>
        ) : lead}
      </div>
      {basis && <span className="models-active__basis" data-testid="fit-basis" title={basis.full}>{basis.short}</span>}
    </div>
  )
}

// DensityToggle is the row density as one button. Pressed means compact; the
// "d" key does the same.
export function DensityToggle({ density, onChange, testId = 'density-toggle' }) {
  const { t } = useTranslation('models')
  const compact = density === 'compact'
  return (
    <Button
      icon={compact ? 'equals' : 'list'}
      aria-pressed={compact}
      aria-label={t('ledger.density.compact')}
      aria-keyshortcuts="d"
      title={t('toolbar.densityTitle')}
      data-testid={testId}
      onClick={() => onChange(compact ? 'comfortable' : 'compact')}
    />
  )
}

// The shortcuts of a ledger page, as the "?" popover lists them.
const KEYS = [
  { keys: ['/'], label: 'ledger.keys.search' },
  { keys: ['↑', '↓'], label: 'ledger.keys.move' },
  { keys: ['↵'], label: 'ledger.keys.install', explore: true },
  { keys: ['o'], label: 'toolbar.keysOpen' },
  { keys: ['d'], label: 'ledger.keys.density' },
  { keys: ['esc'], label: 'ledger.keys.close' },
  { keys: ['?'], label: 'toolbar.keysHelp' },
]

// ShortcutsHelp is the "?" button at the foot of the table and the list it
// opens. The page owns `open`, so the "?" key opens the same list.
export function ShortcutsHelp({ open, onOpenChange, explore = true }) {
  const { t } = useTranslation('models')
  const triggerRef = useRef(null)
  const popId = useId()
  return (
    <>
      <Button
        ref={triggerRef}
        variant="ghost"
        size="sm"
        icon="keyboard"
        className="models-keys-btn"
        aria-label={t('toolbar.keysTitle')}
        aria-keyshortcuts="?"
        title={t('toolbar.keysButtonTitle')}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? popId : undefined}
        data-testid="models-shortcuts-button"
        onClick={() => onOpenChange(!open)}
      />
      <Popover anchor={triggerRef} open={open} onClose={() => onOpenChange(false)} ariaLabel={t('toolbar.keysTitle')} className="models-keys-pop" align="end" id={popId}>
        <div className="models-keys-pop__body" data-testid="models-shortcuts">
          <h2 className="models-keys-pop__title">{t('toolbar.keysTitle')}</h2>
          <dl className="models-keys-pop__list">
            {KEYS.filter(k => explore || !k.explore).map(k => (
              <div key={k.label} className="models-keys-pop__row">
                <dt>{k.keys.map(key => <kbd key={key} className="dk-kbd">{key}</kbd>)}</dt>
                <dd>{t(k.label)}</dd>
              </div>
            ))}
          </dl>
        </div>
      </Popover>
    </>
  )
}
