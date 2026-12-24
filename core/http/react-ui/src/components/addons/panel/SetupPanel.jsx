/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import SideSheet from '../../SideSheet'
import { Button, Callout, LoadError, SkeletonRows, Tag } from '../../ui'
import { emptyRoles, keptAgents, keyWords, tickCounts, toolFacts, remindersOnly } from '../../../addons/delegationModel'
import { localizedText } from '../addonState'
import { grantTitle, list } from '../page/words'
import { useSetupPanel } from './useSetupPanel'
import { usePlaces } from '../../places/usePlaces'
import { canPlace } from '../../places/canPlace'
import { AgentStep, ChangesStep, ReachStep, ReviewStep, ToolsStep, agentChangeWords } from './steps'
import '../addons.css'
import '../page/addonpage.css'
import './panel.css'

// "Set up <add-on> with an agent": drawn by the host, over the add-on's page
// in Add-ons or over the add-on's own. The add-on can ask for it to open and
// nothing else. Every change is made by a button of this panel, pressed by the
// person.
export default function SetupPanel({ app, role = '', onClose, onApplied }) {
  const { t, i18n } = useTranslation('addons')
  const title = localizedText(app, 'title', i18n.language) || app.id
  const panel = useSetupPanel(app, { role, language: i18n.language, onApplied })
  const placing = canPlace(panel.view)
  const places = usePlaces(app.id, { enabled: placing })
  const { steps, step, done, view } = panel
  const index = Math.max(0, steps.indexOf(step))
  const agentName = panel.state?.name || ''
  const heading = done
    ? t(done.partial ? 'panel.partialTitle' : panel.undone ? 'panel.undoneTitle' : 'panel.allSet')
    : t(panel.asks.agent ? 'panel.title' : 'panel.titlePlain', { name: title })
  // The body starts at its top on each step.
  const top = useRef(null)
  useEffect(() => { top.current?.scrollIntoView({ block: 'nearest' }) }, [step, done])

  const next = steps[index + 1]
  const nextBlocked = panel.busy
    || (step === 'agent' && !panel.agent)
    || (step === 'tools' && !panel.toolsReady)
    || (step === 'reach' && panel.missingPurpose)
  const facts = step === 'tools' && panel.toolsReady ? panel.tools.read.tools.map(x => toolFacts(x, { addonId: app.id })) : null
  const counts = facts ? tickCounts(facts, panel.tools.ticked) : null
  const note = step === 'changes' && panel.options ? t('panel.changesTicked', { count: panel.changes.length })
    : counts ? `${t('picker.ticked', { ticked: counts.ticked, total: counts.total })} ${t('picker.split', { read: counts.read, write: counts.write })}`
      : ''

  let footer = null
  if (view && !done) {
    footer = (
      <>
        {index === 0
          ? <Button variant="ghost" onClick={onClose}>{t('catalog.cancel')}</Button>
          : <Button variant="ghost" icon="arrow-left" disabled={panel.busy} onClick={() => panel.setStep(steps[index - 1])} data-testid="panel-back">{t('panel.back')}</Button>}
        <span className="ao-panel__count" role="status">{note}</span>
        {step === 'review'
          ? <Button variant="primary" icon="check" busy={panel.busy} disabled={!panel.canApply} onClick={panel.apply} data-testid="panel-apply">
              {panel.confirmOnly ? t('panel.confirm') : panel.count ? t('panel.apply', { count: panel.count }) : t('panel.nothing')}
            </Button>
          : <Button variant="primary" iconEnd="arrow-right" disabled={nextBlocked} onClick={() => panel.setStep(next)} data-testid="panel-next">{t(`panel.next.${next}`, { name: agentName })}</Button>}
      </>
    )
  } else if (done) {
    const canUndo = !panel.undone && (Object.keys(done.undoes).length > 0 || !done.partial)
    footer = (
      <>
        {canUndo
          ? <Button variant="ghost" icon="undo" busy={panel.busy} disabled={panel.busy} onClick={panel.undo} data-testid="panel-undo">{done.partial ? t('panel.undoAgent') : t('panel.undoAll', { count: done.count })}</Button>
          : <span />}
        <span className="ao-panel__count" />
        {done.partial && !panel.undone && <Button variant="secondary" disabled={panel.busy} onClick={() => panel.again()} data-testid="panel-again">{t('panel.reviewAgain')}</Button>}
        <Button variant="primary" disabled={panel.busy} onClick={onClose} data-testid="panel-close">{t('panel.close', { name: title })}</Button>
      </>
    )
  }

  let body
  if (panel.loadError) body = <LoadError title={t('setup.loadFailed')} error={panel.loadError} onRetry={panel.retry} testId="panel-load-error" />
  else if (!view) body = <SkeletonRows count={3} label={t('setup.loading')} />
  else if (done) body = <Done panel={panel} title={title} />
  else {
    body = (
      <>
        <Problem panel={panel} />
        {remindersOnly(view) && <Callout tone="warn" testId="panel-reminders-only">{t('delegation.remindersOnly')}</Callout>}
        {step === 'agent' && <AgentStep panel={panel} title={title} />}
        {step === 'changes' && <ChangesStep panel={panel} title={title} />}
        {step === 'tools' && <ToolsStep panel={panel} app={app} title={title} />}
        {step === 'reach' && <ReachStep panel={panel} title={title} places={placing ? places : null} />}
        {step === 'review' && <ReviewStep panel={panel} app={app} title={title} places={placing ? places : null} />}
      </>
    )
  }

  return (
    <SideSheet
      wide
      title={heading}
      description={t(done ? 'panel.drawnByDone' : 'panel.drawnBy')}
      closeLabel={t('drawer.close')}
      onClose={onClose}
      pending={panel.busy}
      initialFocus="close"
      labelId="addon-setup-panel-title"
      testId="addon-setup-panel"
      className="ao-panel"
      footer={footer}
      footClass="ao-panel__foot"
      bodyClass="ao-panel__body"
      bodyProps={{ 'data-step': done ? 'done' : step || undefined }}
    >
      <span ref={top} />
      {view && !done && (
        <ol className="ao-steps" aria-label={t('panel.stepsLabel')}>
          {steps.map((id, i) => (
            <li key={id} data-state={i < index ? 'done' : i === index ? 'current' : 'todo'} aria-current={i === index ? 'step' : undefined}>
              <span className="ao-steps__dot" aria-hidden="true">{i < index ? <Icon name="check" /> : i + 1}</span>
              <span className="ao-steps__name">{t(`panel.step.${id}`)}</span>
            </li>
          ))}
        </ol>
      )}
      {view && !done && <p className="ao-steps__short">{t('panel.stepOf', { number: index + 1, count: steps.length, name: t(`panel.step.${step}`) })}</p>}
      {body}
    </SideSheet>
  )
}

// Why the last Apply did not go through.
function Problem({ panel }) {
  const { t, i18n } = useTranslation('addons')
  const problem = panel.problem
  if (!problem) return null
  let words
  if (problem.kind === 'agentChanged') {
    const what = problem.difference.map(d => t(`panel.difference.${d.kind}`, { value: d.kind.startsWith('act') ? grantTitle(t, d.value) : d.value }))
    words = <>{t('panel.agentChanged')} <span className="ao-block ao-sentence" data-testid="panel-difference">{list(what, i18n.language)}</span></>
  } else if (problem.kind === 'setupChanged') words = t('panel.setupChanged')
  else if (problem.kind === 'toolsChanged') words = t('delegation.stale')
  else if (problem.kind === 'ownSession') words = t('delegation.ownSession')
  else words = problem.message || t('delegation.saveFailed')
  return <Callout tone={problem.kind === 'ownSession' ? 'warn' : 'error'} role="alert" testId="panel-problem" data-kind={problem.kind}>{words}</Callout>
}

function Done({ panel, title }) {
  const { t, i18n } = useTranslation('addons')
  const { done, undone, view } = panel
  if (done.partial) {
    return (
      <div className="ao-panel__done" data-testid="panel-partial">
        <Callout tone="error" role="alert">{t('panel.partial', { agent: done.name, name: title })} <span className="ao-block ao-sentence">{done.stale ? t('delegation.stale') : done.message}</span></Callout>
        <h3 className="ao-box__title">{t('panel.appliedToAgent', { agent: done.name })}</h3>
        <ul className="ao-review__lines">
          {done.applied.map(c => <li key={`${c.op}:${c.value}`}><Icon name={undone && !undone.left.length ? 'undo' : 'check'} aria-hidden="true" /><span>{agentChangeWords(c, t, title)}</span></li>)}
        </ul>
        {undone && <Callout tone={undone.left.length ? 'warn' : 'ok'} testId="panel-undone">{undone.left.length ? undone.left.map(k => <span key={k} className="ao-block">{t(`panel.left.${k}`, { agent: done.name })}</span>) : t('panel.agentUndone', { agent: done.name })}</Callout>}
      </div>
    )
  }
  if (undone) {
    const delegationLeft = undone.left.includes('setup') || undone.left.includes('setupChanged')
    return (
      <div className="ao-panel__done" data-testid="panel-undone">
        {undone.left.length === 0
          ? <p>{t(undone.stopped ? 'panel.stopped' : 'setup.undone', { name: title })}</p>
          : (
            <Callout tone="warn" role="alert" actions={delegationLeft && <Button size="sm" variant="danger-ghost" busy={panel.busy} onClick={panel.stop} data-testid="panel-stop">{t('rail.stop')}</Button>}>
              {undone.left.map(k => <span key={k} className="ao-block">{t(`panel.left.${k}`, { agent: done.name })}</span>)}
            </Callout>
          )}
      </div>
    )
  }
  // What is stored now, not what the panel was opened on.
  const empty = emptyRoles(view.roles, keptAgents(done.after).map(a => ({ agent: a.agent, roles: a.roles })))
  return (
    <div className="ao-panel__done" data-testid="panel-done">
      <span className="ao-panel__tick" aria-hidden="true"><Icon name="check" /></span>
      <h3 className="ao-panel__headline">{done.name ? t('panel.doneWith', { name: title, agent: done.name }) : t('panel.donePlain', { name: title })}</h3>
      <p>{t('panel.doneNote', { count: done.count })}</p>
      {empty.length > 0 && (
        <ul className="ao-box ao-rows ao-panel__roles">
          {empty.map(r => (
            <li key={r.id} className="ao-row">
              <span className="ao-row__text"><span className="ao-row__name">{keyWords(r, 'title', i18n.language)} <Tag>{t(r.required ? 'setup.roleNeeded' : 'setup.roleOptional')}</Tag></span></span>
              <Button size="sm" onClick={() => panel.again(r.id)} data-testid={`panel-role-more-${r.id}`}>{t('setup.chooseAgent')}</Button>
            </li>
          ))}
        </ul>
      )}
      <p className="ao-note"><Icon name="info" aria-hidden="true" /> {t('panel.addonTold')}</p>
    </div>
  )
}
