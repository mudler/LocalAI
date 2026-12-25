/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Popover from '../Popover'
import Button from '../ui/Button'
import Switch from '../ui/Switch'
import Segmented from '../ui/Segmented'
import ShortcutsEditor from '../wellknown/ShortcutsEditor'
import HomeCustomiseWidgets from './HomeCustomiseWidgets'
import HomeCustomiseLook from './HomeCustomiseLook'
import HomeBackgroundSheet from './HomeBackgroundSheet'
import { canAddWidget, layoutPatch, machinePatch, showAllWidgets, widgetRows, MAX_WIDGETS, isCustomised } from '../../utils/homeCustomise'
import { RECENT_LAYOUTS } from '../../utils/homeSections'
import './homeCustomise.css'

// The Customise button in the top-right corner of Home and the panel it opens:
// the sections of Home with a switch each, the layout of the recent chats, the
// widgets of home.json, and the ways to go further (the layout editor, the
// assistant). A switch applies at once and is saved for this user only.
//
//   sections        resolveSections(...) for this user
//   home            the home.json document as Home draws it (saved + unsaved)
//   isAdmin         the machine overview and the split layout are for administrators
//   pageAreaOff     an administrator turned the page area off for everyone
//   pageAreaPage    the title of the page the area shows, or ''
//   filesOn         shortcuts can be edited (the files of the user work)
//   commit(change)  saves a change (useHomeCustomise)
//   capture()       called before a change that moves parts of Home (useFlipGlide)
//   onEditLayout()  opens the layout editor of the widgets
//   onAddWidget()   opens the layout editor with a new widget
//   onAsk()         puts the assistant prompt into the composer
//   onChangeBackground()  optional, called when the background sheet opens (the sheet is HomeBackgroundSheet)
//   onError(message)  a change of the look could not be kept
//   onOpenChange(open)  Home makes room for the panel while it is open
export default function HomeCustomise({
  sections, home, isAdmin, pageAreaOff, pageAreaPage, filesOn = true, commit, capture, onEditLayout, onAddWidget, onAsk, onOpenChange, onChangeBackground, onError, defaultLookOpen,
}) {
  const { t } = useTranslation('home')
  const [open, setOpenState] = useState(false)
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  const [backgroundOpen, setBackgroundOpen] = useState(false)
  const anchor = useRef(null)
  const panelId = useId()
  const setOpen = (v) => { setOpenState(v); onOpenChange?.(v) }
  useEffect(() => () => onOpenChange?.(false), [onOpenChange])

  return (
    <div className="hc-anchor">
      <Button
        ref={anchor} variant="ghost" size="sm" icon="sliders"
        aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? panelId : undefined}
        onClick={() => setOpen(!open)} data-testid="home-customise"
      >
        {t('customise.button')}
      </Button>
      <Popover
        anchor={anchor} open={open} onClose={() => setOpen(false)} align="end" id={panelId}
        ariaLabel={t('customise.title')} className="hc-popover"
      >
        <Panel
          sections={sections} home={home} isAdmin={isAdmin} pageAreaOff={pageAreaOff} pageAreaPage={pageAreaPage} filesOn={filesOn}
          commit={commit} capture={capture}
          onEditShortcuts={() => { setOpen(false); setShortcutsOpen(true) }}
          onEditLayout={() => { setOpen(false); onEditLayout?.() }}
          onAddWidget={() => { setOpen(false); onAddWidget?.() }}
          onAsk={() => { setOpen(false); onAsk?.() }}
          onChangeBackground={() => { setOpen(false); setBackgroundOpen(true); onChangeBackground?.() }}
          onNavigate={() => setOpen(false)} onError={onError} defaultLookOpen={defaultLookOpen}
        />
      </Popover>
      <Popover anchor={anchor} open={shortcutsOpen} onClose={() => setShortcutsOpen(false)} align="end" ariaLabel={t('customise.editShortcuts')}>
        <ShortcutsEditor onDone={() => setShortcutsOpen(false)} />
      </Popover>
      {backgroundOpen && <HomeBackgroundSheet onClose={() => setBackgroundOpen(false)} onError={onError} />}
    </div>
  )
}

function Row({ id, name, sub, checked, onChange, disabled, children, testId }) {
  return (
    <div className="hc-row">
      <div className="hc-row__text">
        <span className="hc-row__name" id={id}>{name}</span>
        {sub && <span className="hc-row__sub">{sub}</span>}
      </div>
      {children}
      <Switch checked={checked} labelledBy={id} onChange={onChange} disabled={disabled} testId={testId} />
    </div>
  )
}

function Panel({ sections, home, isAdmin, pageAreaOff, pageAreaPage, filesOn, commit, capture, onEditShortcuts, onEditLayout, onAddWidget, onAsk, onChangeBackground, onNavigate, onError, defaultLookOpen }) {
  const { t } = useTranslation('home')
  const { t: tw } = useTranslation('workspace')
  const body = useRef(null)

  // The first switch takes the focus; Tab walks the panel and Esc closes it
  // (the popover), which gives the focus back to the button.
  useEffect(() => { body.current?.querySelector('[role="switch"]')?.focus() }, [])

  const rows = widgetRows(home)
  const sectionChange = (patch) => { capture?.(); commit({ sections: patch }) }
  const widgetChange = (fn) => { capture?.(); commit({ widgets: fn }) }
  const layout = sections.recent.layout
  const layoutOptions = RECENT_LAYOUTS
    .filter(id => id !== 'split' || isAdmin)
    .map(id => ({ id, label: t(`customise.layouts.${id}`), disabled: !sections.recent.shown }))
  const reset = () => {
    capture?.()
    commit({
      sections: { recent: undefined, machine: undefined, shortcuts: undefined, pageArea: undefined, examples: undefined },
      widgets: showAllWidgets,
    })
  }

  return (
    <div className="hc-panel" ref={body} data-testid="home-customise-panel">
      <div className="hc-head">
        <h2 className="hc-title" id="hc-title">{t('customise.title')}</h2>
        <Button variant="ghost" size="sm" onClick={reset} disabled={!isCustomised(home)} data-testid="home-customise-reset">
          {t('customise.reset')}
        </Button>
      </div>
      <div className="hc-body">
        <p className="hc-lede">{t('customise.lede')}</p>

        <h3 className="hc-group">{t('customise.sections')}</h3>
        <Row id="hc-recent" name={t('customise.recent')} checked={sections.recent.shown} testId="home-customise-recent"
          onChange={(on) => sectionChange({ recent: { shown: on } })}
        />
        <div className="hc-layout">
          <Segmented
            mode="radio" label={t('customise.layoutLabel')} options={layoutOptions} value={layout}
            onChange={(id) => sectionChange(layoutPatch(id))} itemTestId="home-customise-layout-"
          />
          <p className="hc-note" id="hc-layout-note">{t(`customise.layoutNote.${layout}`)}</p>
        </div>
        {isAdmin && (
          <Row id="hc-machine" name={t('customise.machine')} sub={layout === 'split' ? t('customise.machineSplit') : t('customise.machineSub')}
            checked={sections.machine} testId="home-customise-machine"
            onChange={(on) => sectionChange(machinePatch(on, sections))}
          />
        )}
        <Row id="hc-shortcuts" name={t('customise.shortcuts')} checked={sections.shortcuts} testId="home-customise-shortcuts"
          onChange={(on) => sectionChange({ shortcuts: on })}
        >
          {filesOn && (
            <button type="button" className="hc-link" onClick={onEditShortcuts} data-testid="home-customise-edit-shortcuts">
              {t('customise.edit')}
            </button>
          )}
        </Row>
        <Row id="hc-area" name={t('customise.pageArea')}
          sub={pageAreaOff ? tw('wellKnown.home.area.pickOff') : (pageAreaPage || t('customise.pageAreaNone'))}
          checked={sections.pageArea && (!!pageAreaPage || pageAreaOff)} disabled={pageAreaOff || !pageAreaPage} testId="home-customise-pagearea"
          onChange={(on) => sectionChange({ pageArea: on })}
        />
        <Row id="hc-examples" name={t('customise.examples')} sub={t('customise.examplesSub')} checked={sections.examples} testId="home-customise-examples"
          onChange={(on) => sectionChange({ examples: on })}
        />

        <div className="hc-group hc-group--count">
          <h3>{t('customise.widgets')}</h3>
          <span className="hc-count">{t('customise.widgetCount', { n: rows.length, max: MAX_WIDGETS })}</span>
        </div>
        <HomeCustomiseWidgets rows={rows} onChange={widgetChange} />
        <div className="hc-actions">
          <button
            type="button" className="hc-link" onClick={onAddWidget} disabled={!canAddWidget(rows.length)}
            title={canAddWidget(rows.length) ? undefined : t('customise.addFull', { max: MAX_WIDGETS })} data-testid="home-customise-add"
          >
            <Icon name="plus" /> {t('customise.add')}
          </button>
          <button type="button" className="hc-link" onClick={onEditLayout} data-testid="home-customise-layout-editor">
            {t('customise.layoutEditor')} <Icon name="arrow-right" />
          </button>
        </div>
        <HomeCustomiseLook onChangeBackground={onChangeBackground} onNavigate={onNavigate} onError={onError} defaultOpen={defaultLookOpen} />
      </div>
      <div className="hc-foot">
        <button type="button" className="hc-assistant" onClick={onAsk} data-testid="home-customise-assistant">
          <Icon name="sparkles" />
          <span className="hc-assistant__text">
            <span className="hc-row__name">{t('customise.assistant')}</span>
            <span className="hc-row__sub">{t('customise.assistantSub')}</span>
          </span>
          <Icon name="arrow-right" />
        </button>
        <p className="hc-keys">
          <kbd className="dk-kbd">Tab</kbd> {t('customise.keyTab')} <kbd className="dk-kbd">Space</kbd> {t('customise.keySpace')} <kbd className="dk-kbd">Esc</kbd> {t('customise.keyEsc')}
        </p>
      </div>
    </div>
  )
}
