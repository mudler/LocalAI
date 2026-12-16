/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button, ListPicker } from '../ui'
import { setupSummary } from '../../utils/setupSummary'
import './composerpickers.css'
import './setups.css'

// How many setups get a tab of their own. The rest stay in the "more" menu,
// which lists every setup.
const TAB_COUNT = 4

// The setup tabs on top of the Home composer: one toggle per saved setup, and
// a menu with all of them, Save as and Manage. The active tab says when the
// composer left the setup ("edited") or kept another model for a missing one.
//
//   list, activeId   the saved setups and the one in use
//   edited           the composer differs from the active setup
//   missing          the model of the active setup is not installed
//   inactiveReason   when set the tabs are off and this is why (a saved agent
//                    decides the chat)
//   reasonId         the id of the visible text that gives inactiveReason
//   onPick(setup), onSaveAs(), onManage()
export default function SetupTabs({ list, activeId, edited, missing = false, inactiveReason = '', reasonId, onPick, onSaveAs, onManage }) {
  const { t } = useTranslation('chat')
  const active = list.find((s) => s.id === activeId)
  const pickerRef = useRef(null)
  // A footer action closes the menu first, as a pick does.
  const then = (fn) => () => { pickerRef.current?.close(); fn() }
  const items = useMemo(() => list.map((s) => ({
    id: s.id,
    label: s.name,
    description: setupSummary(s, t),
    secondary: s.model || t('setup.noModel'),
    setup: s,
  })), [list, t])
  // The active setup always has a tab, also when it is past the first ones.
  const tabs = list.slice(0, TAB_COUNT)
  if (active && !tabs.includes(active)) tabs[TAB_COUNT - 1] = active
  const state = (
    <>
      {edited && <span className="cp-tag" data-testid="setup-chip-edited">{t('setup.edited')}</span>}
      {missing && <Icon name="warning" className="setup-tab__warn" title={t('setup.modelMissingShort')} />}
    </>
  )

  return (
    <div className="setup-tabs" data-testid="setup-chip" role="group" aria-label={t('setup.menuTitle')}>
      {tabs.map((s) => (
        <button
          key={s.id}
          type="button"
          className="setup-tab"
          data-testid={`setup-tab-${s.id}`}
          aria-pressed={s === active}
          aria-describedby={inactiveReason ? reasonId : undefined}
          disabled={!!inactiveReason}
          title={inactiveReason || setupSummary(s, t)}
          onClick={() => { if (s !== active || edited) onPick(s) }}
        >
          <span className="setup-tab__name" data-testid={s === active ? 'setup-chip-name' : undefined}>{s.name}</span>
          {s === active && state}
        </button>
      ))}
      <ListPicker
        ref={pickerRef}
        items={items}
        value={active ? active.id : ''}
        onPick={(row) => onPick(row.setup)}
        openable
        heading={t('setup.menuTitle')}
        emptyText={t('setup.empty')}
        label={t('setup.menuTitle')}
        disabled={!!inactiveReason}
        describedBy={inactiveReason ? reasonId : undefined}
        menuClassName="setup-menu"
        testId="setup-chip"
        triggerProps={{ 'data-testid': 'setup-chip-button', title: inactiveReason || t('setup.title') }}
        triggerContent={(
          <>
            {!active && <Icon name="sliders" />}
            {/* With no tab in use the menu button carries the name "Setup". */}
            {!active && <span className="home-chip__text" data-testid="setup-chip-name">{t('setup.chip')}</span>}
            {active && <Icon name="more" />}
            {active && <span className="sr-only">{t('setup.more')}</span>}
          </>
        )}
        renderRow={(row, { selected }) => (
          <>
            <span className="home-menu__main" data-testid={`setup-option-${row.id}`}>
              <span className="home-menu__line"><span className="home-menu__label">{row.label}</span></span>
              <span className="home-menu__desc">{row.description}</span>
            </span>
            <small>{row.secondary}</small>
            {selected && <Icon name="check" className="home-menu__check" title={t('setup.active')} />}
          </>
        )}
        footer={(
          <div className="setup-menu__foot">
            <Button size="sm" variant="ghost" icon="plus" data-testid="setup-save-as" onClick={then(onSaveAs)}>{t('setup.saveAs')}</Button>
            {list.length > 0 && <Button size="sm" variant="ghost" icon="settings" data-testid="setup-manage" onClick={then(onManage)}>{t('setup.manage')}</Button>}
          </div>
        )}
      />
    </div>
  )
}
