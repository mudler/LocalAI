/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { approvalOf, workflowActs } from '../../../utils/automationGraph'
import Icon from '../../Icon'
import ReportsTo from '../../agents/ReportsTo'
import { ProjectChip } from '../../projects/ProjectChip'
import ProblemsList from './ProblemsList'
import { KEEP_CHOICES } from './bits'
import DurationSelect from './DurationSelect'

const RUN_LIMITS = [300, 900, 1800, 3600, 7200, 21600, 43200, 86400]

// The panel with no step selected: the name, the problems, what it may do
// on its own and how long the runs keep their details.
export default function AboutPanel({ meta, setMeta, problems, onSelect, titleOf, doc, ctx, workflow, project, projects = [] }) {
  const { t } = useTranslation('agents')
  const acts = workflow ? workflowActs(doc, meta.acts, ctx) : meta.acts || []
  // The steps that would ask a person: the approvals are off on the server, so they run without asking.
  const skipped = doc.steps.filter((s) => approvalOf(s, ctx.approvals).skipped).length
  const actWords = (a) => (a === 'act.send' ? t('automations.about.actSend') : a.startsWith('act.addons:') ? t('automations.about.actAddon', { addon: a.slice(11) }) : a)
  return (
    <div className="au-inspector" data-testid="au-about">
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-meta-name">{t('jobs.edit.name')}</label>
        <input id="au-meta-name" className="dk-input" value={meta.name} maxLength={80} data-testid="au-name" onChange={(e) => setMeta({ name: e.target.value })} />
      </div>
      {workflow && (
        <div className="dk-field">
          <label className="dk-label" htmlFor="au-meta-desc">{t('automations.about.description')}</label>
          <textarea id="au-meta-desc" className="dk-textarea" rows={2} value={meta.description || ''} onChange={(e) => setMeta({ description: e.target.value })} />
        </div>
      )}
      {workflow && (
        <div className="dk-field">
          <label className="dk-label" htmlFor="au-meta-project">{t('automations.about.project')}</label>
          <span className="dk-select-wrap">
            <select id="au-meta-project" className="dk-select" value={meta.project_id || ''} data-testid="au-project"
              onChange={(e) => setMeta({ project_id: e.target.value })}>
              <option value="">{t('automations.about.noProject')}</option>
              {projects.filter((p) => p.status !== 'archived' || p.id === meta.project_id).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </span>
          <p className="dk-hint">{t('automations.about.projectHint')}</p>
        </div>
      )}
      {ctx.trigger && !workflow && (
        <dl className="ag-facts au-facts" data-testid="au-facts">
          {project && <><dt>{t('jobs.task.project')}</dt><dd data-testid="task-project"><ProjectChip project={project} testId="task-project-chip" /></dd></>}
          <dt>{t('jobs.reports.label')}</dt><dd data-testid="task-reports"><ReportsTo trigger={ctx.trigger} icons={ctx.icons} /></dd>
        </dl>
      )}
      {skipped > 0 && (
        <p className="au-approval" data-testid="au-approvals-off">
          <Icon name="shield" /> {t('automations.about.approvalsOff', { count: skipped })}
        </p>
      )}
      <section className="au-insp-sec">
        <h3>{t('automations.problems.heading')}</h3>
        <ProblemsList problems={problems} onSelect={onSelect} titleOf={titleOf} />
      </section>
      {workflow && (
        <section className="au-insp-sec" data-testid="au-permissions">
          <h3>{t('automations.about.permissions')}</h3>
          {acts.length === 0
            ? <p className="dk-hint">{t('automations.about.noActs')}</p>
            : <ul className="au-plain-list">{acts.map((a) => <li key={a}>{actWords(a)}</li>)}</ul>}
          <p className="dk-hint">{t('automations.about.actsHint')}</p>
        </section>
      )}
      {workflow && (
        <section className="au-insp-sec">
          <h3>{t('automations.about.runs')}</h3>
          <div className="dk-field">
            <label className="dk-label" htmlFor="au-keep">{t('automations.about.keep')}</label>
            <span className="dk-select-wrap">
              <select id="au-keep" className="dk-select" value={meta.keep_details_seconds} onChange={(e) => setMeta({ keep_details_seconds: Number(e.target.value) })}>
                {KEEP_CHOICES.map((s) => <option key={s} value={s}>{t(`automations.about.keep${s}`)}</option>)}
              </select>
            </span>
            <p className="dk-hint">{t('automations.about.keepHint')}</p>
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="au-run-timeout">{t('automations.about.timeout')}</label>
            <DurationSelect id="au-run-timeout" value={meta.limits?.run_timeout_seconds} choices={RUN_LIMITS} fallback={3600} testId="au-run-timeout"
              onChange={(v) => setMeta({ limits: { ...meta.limits, run_timeout_seconds: v } })} />
            <p className="dk-hint">{t('automations.about.timeoutHint')}</p>
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor="au-run-par">{t('automations.about.parallel')}</label>
            <span className="dk-select-wrap">
              <select id="au-run-par" className="dk-select" value={meta.limits?.max_parallel || ''}
                onChange={(e) => setMeta({ limits: { ...meta.limits, max_parallel: Number(e.target.value) || undefined } })}>
                <option value="">{t('automations.about.parallelDefault', { value: 4 })}</option>
                {[1, 2, 4, 8, 16].map((n) => <option key={n} value={n}>{n}</option>)}
              </select>
            </span>
            <p className="dk-hint">{t('automations.about.parallelHint')}</p>
          </div>
        </section>
      )}
    </div>
  )
}
