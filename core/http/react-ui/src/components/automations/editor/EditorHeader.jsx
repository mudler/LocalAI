/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import ActionMenu from '../../ActionMenu'
import { Button, StatusChip, Switch, Tabs } from '../../ui'

// The bar of the editor: the name and state, the tabs and the actions.
export default function EditorHeader({
  back, name, on, trigger, workflow, tab, view, setParam, busy, saving, touched,
  onAbout, onExport, onDelete, onTestRun, onSave, onToggle,
}) {
  const { t } = useTranslation(['agents', 'chats'])
  const stateChip = on
    ? <StatusChip tone="ok" label={t('automations.editor.on')} testId="au-editor-state" />
    : <StatusChip tone="idle" label={t(workflow || trigger ? 'automations.editor.off' : 'automations.editor.draft')} testId="au-editor-state" />
  return (
    <header className="au-bar">
      <div className="au-bar__title">
        {back}
        <h1 data-testid="au-editor-name">{name || t('automations.untitled')}</h1>
        {stateChip}
        {(trigger?.watch) && <StatusChip tone="accent" label={t('automations.editor.watch')} />}
      </div>
      <div className="au-bar__tabs">
        <Tabs variant="pill" label={t('automations.editor.tabs')} value={tab} onChange={(v) => setParam({ tab: v === 'runs' ? 'runs' : '', run: '' })} itemTestId="au-tab-"
          items={[{ id: 'edit', label: t('automations.editor.edit'), icon: 'edit' }, { id: 'runs', label: t('automations.editor.runs'), icon: 'history' }]} />
        {tab === 'edit' && (
          <Tabs variant="pill" label={t('automations.editor.views')} value={view} onChange={(v) => setParam({ view: v === 'form' ? 'form' : '' })} itemTestId="au-view-"
            items={[{ id: 'graph', label: t('automations.editor.graph'), icon: 'nodes' }, { id: 'form', label: t('automations.editor.form'), icon: 'list' }]} />
        )}
      </div>
      <div className="au-bar__acts">
        <ActionMenu ariaLabel={t('automations.editor.more')} items={[
          { key: 'about', icon: 'info', label: t('automations.editor.about'), hidden: view !== 'graph' || tab !== 'edit', onClick: onAbout },
          { key: 'export', icon: 'download', label: t('automations.editor.export'), testId: 'au-export', hidden: !trigger && !workflow, onClick: onExport },
          { key: 'delete', icon: 'trash', label: t('automations.editor.delete'), danger: true, testId: 'au-delete', onClick: onDelete },
        ]} />
        <Button icon="play" busy={busy === 'run'} onClick={() => onTestRun()} data-testid="au-test-run" disabled={!workflow && !trigger}>{t('automations.editor.testRun')}</Button>
        <Button variant={touched ? 'primary' : 'secondary'} icon="save" busy={saving} disabled={!touched} onClick={onSave} data-testid="au-editor-save">{t('automations.editor.save')}</Button>
        <span className="au-bar__switch">
          <Switch checked={on} onChange={onToggle} disabled={busy === 'toggle'} label={t(on ? 'automations.editor.turnOff' : 'automations.editor.turnOn')} testId="au-editor-switch" />
          <span aria-hidden="true">{t(on ? 'automations.list.on' : 'automations.list.off')}</span>
        </span>
      </div>
    </header>
  )
}
