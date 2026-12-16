/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../../../Icon'
import StartFields from '../../StartFields'

// The start: the same parts as the wizard, without the choice of kind. A
// workflow with no trigger runs by hand only. The start of a watch with
// steps says what stays as it was (the reminders) and what the steps
// replace, and may also take the moves of the time of an item.
export default function StartPanel({ step, update, ctx }) {
  const { t } = useTranslation('agents')
  if (!ctx.trigger) return <p className="dk-hint" data-testid="au-start-byhand">{t('automations.editor.byHand')}</p>
  const watchFlow = !!ctx.trigger.watch && !ctx.simple
  const config = step?.config || {}
  return (
    <div className="au-panel-start">
      {watchFlow && (
        <div className="aj-form" data-testid="au-start-watch">
          <p className="au-approval"><Icon name="bell" /> {t('automations.start.remindersKept')}</p>
          <p className="dk-hint">{t('automations.start.insteadOfChat')}</p>
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!config.moved} data-testid="au-start-moved"
              onChange={(e) => update({ config: { ...config, moved: e.target.checked || undefined } })} />
            {t('automations.start.moved')}
          </label>
          <p className="dk-hint">{t('automations.start.movedHint')}</p>
        </div>
      )}
      <StartFields d={ctx.d} set={ctx.set} starts={ctx.catalog.starts} sources={ctx.sources} folders={ctx.folders} allowed={ctx.allowed}
        folderIssue={ctx.folderIssue} fields={ctx.draftFields} chooseKind={false} trigger={ctx.trigger} noFiles={ctx.noFiles} describe={ctx.describe} compact />
    </div>
  )
}
