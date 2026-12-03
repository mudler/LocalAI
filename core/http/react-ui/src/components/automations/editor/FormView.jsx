/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { runOrder } from '../../../utils/automationGraph'
import { kindOf } from '../nodes/registry'
import { PANELS } from '../nodes/panels'
import Icon from '../../Icon'
import { Button } from '../../ui'
import StartFields from '../StartFields'
import { Section } from '../WizardBits'
import { stepTitle } from './bits'

// The same automation as a form: the start in the parts of the wizard, then
// what it does. A one-step automation edits its step here; a workflow lists
// its steps, each opening in the graph.
export default function FormView({ ctx, doc, onChange, meta, setMeta, onEditStep, onAddSteps, advanced }) {
  const { t } = useTranslation(['agents', 'chats'])
  const steps = runOrder(doc).filter((s) => s.kind !== 'start')
  const single = ctx.simple ? steps[0] : null
  const Panel = single ? PANELS[single.kind] : null
  const update = (patch) => onChange({ ...doc, steps: doc.steps.map((s) => (s.id === single.id ? { ...s, ...patch } : s)) }, { step: single.id })
  return (
    <div className="au-formview au-wizard" data-testid="au-formview">
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-form-name">{t('jobs.edit.name')}</label>
        <input id="au-form-name" className="dk-input" value={meta.name} maxLength={80} onChange={(e) => setMeta({ name: e.target.value })} />
      </div>
      {ctx.trigger
        ? <StartFields d={ctx.d} set={ctx.set} starts={ctx.catalog.starts} sources={ctx.sources} folders={ctx.folders} allowed={ctx.allowed}
            folderIssue={ctx.folderIssue} fields={ctx.draftFields} chooseKind={false} trigger={ctx.trigger} noFiles={ctx.noFiles} describe={ctx.describe} />
        : <p className="dk-hint">{t('automations.editor.byHand')}</p>}
      <Section n={ctx.trigger ? 4 : 1} title={t('automations.step.what')} testId="au-form-do">
        {single && Panel && <Panel step={single} update={update} ctx={ctx} fields={[]} />}
        {!single && (
          <ul className="au-form-steps" data-testid="au-form-steps">
            {steps.map((s) => (
              <li key={s.id}>
                <span className="au-node__tile" aria-hidden="true"><Icon name={kindOf(s.kind).icon} /></span>
                <span className="au-form-steps__names"><small>{t(kindOf(s.kind).label)}</small><b>{stepTitle(s, ctx, t)}</b></span>
                <Button size="sm" variant="ghost" icon="nodes" onClick={() => onEditStep(s.id)}>{t('automations.form.editInGraph')}</Button>
              </li>
            ))}
          </ul>
        )}
        <div>
          <Button size="sm" icon="plus" onClick={onAddSteps} data-testid="au-form-more">{t('automations.form.moreSteps')}</Button>
        </div>
      </Section>
      {ctx.trigger && (
        <details data-testid="au-advanced">
          <summary>{t('automations.advanced')}</summary>
          {advanced}
        </details>
      )}
    </div>
  )
}
