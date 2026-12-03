/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { connect, removeLink, removeStep, resolveField, stepChoices, typeFits, upstreamGives, withSample } from '../../../utils/automationGraph'
import { fixedInputs, kindOf, portsOf } from '../nodes/registry'
import { PANELS } from '../nodes/panels'
import Icon from '../../Icon'
import { Button, Callout, Tag } from '../../ui'
import { eachCap, retryChoices, stepTitle } from './bits'
import DurationSelect from './DurationSelect'
import AskSettings from './AskSettings'

const STEP_LIMITS = [60, 300, 600, 900, 1800, 3600, 7200, 21600]

function FieldChips({ f }) {
  const { t } = useTranslation('agents')
  return (
    <span className="au-chips">
      <Tag mono>{t(`automations.types.${f.type || 'text'}`, { defaultValue: f.type })}{f.items ? ` · ${t(`automations.types.${f.items}`, { defaultValue: f.items })}` : ''}</Tag>
      {f.required && <Tag tone="accent">{t('automations.data.required')}</Tag>}
      {(f.label || f.description) && <span className="au-chips__desc">{f.description || f.label}</span>}
      {f.example && <span className="au-chips__ex">{t('automations.data.example', { value: String(f.example).slice(0, 60) })}</span>}
    </span>
  )
}

// The inspector of one step: its own settings, what it takes and where each
// input comes from, what it gives, "Run once for each item", what happens
// before it runs, and its time limit and retries.
export default function StepPanel({ step, doc, ctx, onChange, onSelect, onTest, testing, test, tests, problems }) {
  const { t } = useTranslation(['agents', 'chats'])
  const k = kindOf(step.kind)
  const Panel = PANELS[step.kind]
  const ports = portsOf(step, ctx)
  const update = (patch) => {
    const next = { ...step, ...patch }
    // The line into an input that the step no longer takes goes.
    const takes = kindOf(next.kind).dropsStaleLinks ? new Set(portsOf(next, ctx).takes.map((f) => f.path)) : null
    const links = takes ? doc.links.filter((l) => l.to !== step.id || !l.input || takes.has(l.input)) : doc.links
    onChange({ ...doc, steps: doc.steps.map((s) => (s.id === step.id ? next : s)), links }, { step: step.id })
  }
  // An output that declares no fields shows those of the last test run of
  // its step, so a field of an add-on result can be picked.
  const before = upstreamGives(doc, step.id, ctx).map((g) => ({ ...g, field: withSample(g.field, tests?.[g.step.id]?.result?.outputs?.[g.field.path]) }))
  const titleOf = (id) => {
    const s = doc.steps.find((x) => x.id === id)
    return s ? stepTitle(s, ctx, t) : id
  }
  const inLinks = doc.links.map((l, i) => ({ ...l, i })).filter((l) => l.to === step.id)
  const outLinks = doc.links.map((l, i) => ({ ...l, i })).filter((l) => l.from === step.id)
  const thenFrom = inLinks.filter((l) => !l.field)
  const drop = (i) => onChange(removeLink(doc, i))
  const link = (input, value) => {
    const [from, field, other] = JSON.parse(value)
    if (other) { setCustom({ input, from, path: field }); return }
    const r = connect(doc, { from, field, to: step.id, input })
    if (r.doc) onChange(r.doc)
  }
  // "Another field…": a path the outputs do not declare, such as a field of
  // an add-on result, typed by the person.
  const [custom, setCustom] = useState(null)
  const applyCustom = () => {
    const path = custom.path.trim().replace(/^\.+|\.+$/g, '')
    if (!path) return
    const r = connect(doc, { from: custom.from, field: path, to: step.id, input: custom.input })
    if (r.doc) onChange(r.doc)
    setCustom(null)
  }
  const givesOf = (id) => before.filter((g) => g.step.id === id).map((g) => g.field)
  const fromSteps = before.map((g) => g.step).filter((st, i, all) => all.findIndex((x) => x.id === st.id) === i)
  const pathFields = fromSteps.flatMap((st) => stepChoices(givesOf(st.id))).filter((f, i, all) => all.findIndex((x) => x.path === f.path) === i)
  const listInputs = ports.takes.filter((f) => f.type === 'list')
  const eachable = k.eachable && !ctx.simple
  const cap = eachCap(ctx.catalog)
  const [adv, setAdv] = useState(!!(step.time_limit_seconds || step.retry))

  return (
    <div className="au-inspector" data-testid="au-step-panel">
      <div className="au-inspector__head">
        <span className="au-node__tile" aria-hidden="true"><Icon name={k.icon} /></span>
        <span className="au-inspector__kind">{t(k.label)}</span>
      </div>

      {step.kind !== 'start' && !k.local && !ctx.simple && (
        <div className="dk-field">
          <label className="dk-label" htmlFor={`au-step-title-${step.id}`}>{t('automations.step.name')}</label>
          <input id={`au-step-title-${step.id}`} className="dk-input" value={step.title || ''} placeholder={stepTitle({ ...step, title: '' }, ctx, t)} maxLength={80}
            data-testid="au-step-title" onChange={(e) => update({ title: e.target.value })} />
          <p className="dk-hint">{t('automations.step.nameHint')}</p>
        </div>
      )}

      {problems.length > 0 && (
        <Callout tone="error" title={t('automations.problems.title', { count: problems.length })} testId="au-step-problems">
          <ul className="au-plain-list">{problems.map((p, i) => <li key={i}>{p.text}</li>)}</ul>
        </Callout>
      )}

      {Panel && <Panel step={step} update={update} ctx={ctx} fields={pathFields} />}

      {!k.local && step.kind !== 'start' && (
        <section className="au-insp-sec" data-testid="au-takes">
          <h3>{t('automations.step.takes')}</h3>
          {ports.takes.length === 0 && <p className="dk-hint">{t('automations.step.takesNone')}</p>}
          <ul className="au-ports">
            {ports.takes.map((f) => {
              const l = inLinks.find((x) => x.input === f.path)
              const fixed = fixedInputs(step).includes(f.path)
              const src = l && resolveField(givesOf(l.from), l.field)
              return (
                <li key={f.path} className="au-port-row" data-testid={`au-take-${f.path}`}>
                  <div className="au-port-row__name"><code>{f.path}</code><FieldChips f={f} /></div>
                  {fixed ? <p className="dk-hint">{t('automations.step.fixed')}</p> : l ? (
                    <div className="au-port-row__from">
                      <Icon name="corner-down-right" />
                      <span>{t('automations.step.from', { step: titleOf(l.from), field: l.field })}</span>
                      <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.step.unlink', { field: f.path })} onClick={() => drop(l.i)} />
                      {src && !typeFits(src.type, f.type) && (
                        <p className="dk-field-error au-port-row__note">{t('automations.step.mismatch', { from: t(`automations.types.${src.type}`, { defaultValue: src.type }), to: t(`automations.types.${f.type}`, { defaultValue: f.type }) })}</p>
                      )}
                    </div>
                  ) : (
                    custom?.input === f.path ? (
                      <div className="au-port-row__custom">
                        <label className="dk-label" htmlFor={`au-path-${step.id}-${f.path}`}>{t('automations.step.otherPath', { step: titleOf(custom.from) })}</label>
                        <div className="au-port-row__from">
                          <input id={`au-path-${step.id}-${f.path}`} className="dk-input dk-input--mono" value={custom.path} spellCheck={false} autoFocus
                            placeholder={t('automations.step.otherPathEg')} data-testid={`au-path-${f.path}`}
                            onChange={(e) => setCustom({ ...custom, path: e.target.value })}
                            onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); applyCustom() } if (e.key === 'Escape') setCustom(null) }} />
                          <Button size="sm" onClick={applyCustom} disabled={!custom.path.trim()} data-testid={`au-path-use-${f.path}`}>{t('automations.step.otherPathUse')}</Button>
                          <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.step.otherPathCancel')} onClick={() => setCustom(null)} />
                        </div>
                        <p className="dk-hint">{t('automations.step.otherPathHint')}</p>
                      </div>
                    ) : (
                      <span className="dk-select-wrap">
                        <select className="dk-select" value="" aria-label={t('automations.step.useField', { field: f.path })} data-testid={`au-use-${f.path}`}
                          onChange={(e) => e.target.value && link(f.path, e.target.value)}>
                          <option value="">{t('automations.step.useFieldShort')}</option>
                          {fromSteps.map((st) => (
                            <optgroup key={st.id} label={stepTitle(st, ctx, t)}>
                              {stepChoices(givesOf(st.id)).map((c) => (
                                <option key={c.path} value={JSON.stringify([st.id, c.path])}>
                                  {`${c.path}${typeFits(c.type, f.type) ? '' : ` (${t(`automations.types.${c.type}`, { defaultValue: c.type })})`}`}
                                </option>
                              ))}
                              <option value={JSON.stringify([st.id, `${givesOf(st.id)[0]?.path || ''}.`, true])}>{t('automations.step.otherPathPick')}</option>
                            </optgroup>
                          ))}
                        </select>
                      </span>
                    )
                  )}
                </li>
              )
            })}
          </ul>
          {thenFrom.length > 0 && (
            <ul className="au-plain-list au-then-list">
              {thenFrom.map((l) => (
                <li key={l.i}>
                  <Icon name="arrow-right" /> {t('automations.step.after', { step: titleOf(l.from) })}
                  {!ctx.simple && <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.step.unthen', { step: titleOf(l.from) })} onClick={() => drop(l.i)} />}
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      {eachable && (
        <section className="au-insp-sec" data-testid="au-each">
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!step.each} data-testid="au-each-on"
              onChange={(e) => update({ each: e.target.checked ? { field: (listInputs[0] || ports.takes[0])?.path || '', cap, parallel: 1, on_fail: 'stop' } : undefined })} />
            {t('automations.each.on')}
          </label>
          {step.each && (
            <div className="aj-form au-each">
              <div className="dk-field">
                <label className="dk-label" htmlFor={`au-each-f-${step.id}`}>{t('automations.each.list')}</label>
                <span className="dk-select-wrap">
                  <select id={`au-each-f-${step.id}`} className="dk-select" value={step.each.field} onChange={(e) => update({ each: { ...step.each, field: e.target.value } })}>
                    {!step.each.field && <option value="">{t('automations.each.pick')}</option>}
                    {ports.takes.map((f) => <option key={f.path} value={f.path}>{f.path}</option>)}
                  </select>
                </span>
              </div>
              <div className="aj-row2">
                <div className="dk-field aj-time">
                  <label className="dk-label" htmlFor={`au-each-c-${step.id}`}>{t('automations.each.cap')}</label>
                  <input id={`au-each-c-${step.id}`} className="dk-input" type="number" min={1} max={cap} value={step.each.cap || cap}
                    onChange={(e) => update({ each: { ...step.each, cap: Number(e.target.value) || 0 } })} />
                </div>
                <div className="dk-field aj-time">
                  <label className="dk-label" htmlFor={`au-each-p-${step.id}`}>{t('automations.each.parallel')}</label>
                  <input id={`au-each-p-${step.id}`} className="dk-input" type="number" min={1} max={cap} value={step.each.parallel || 1}
                    onChange={(e) => update({ each: { ...step.each, parallel: Number(e.target.value) || 0 } })} />
                </div>
              </div>
              <div className="dk-field">
                <label className="dk-label" htmlFor={`au-each-o-${step.id}`}>{t('automations.each.onFail')}</label>
                <span className="dk-select-wrap">
                  <select id={`au-each-o-${step.id}`} className="dk-select" value={step.each.on_fail || 'stop'} onChange={(e) => update({ each: { ...step.each, on_fail: e.target.value } })}>
                    <option value="stop">{t('automations.each.stop')}</option>
                    <option value="continue">{t('automations.each.continue')}</option>
                  </select>
                </span>
              </div>
            </div>
          )}
        </section>
      )}

      {ports.gives.length > 0 && (
        <section className="au-insp-sec" data-testid="au-gives">
          <h3>{t('automations.step.gives')}</h3>
          <ul className="au-ports">
            {ports.gives.map((f) => {
              const to = outLinks.filter((l) => l.field === f.path)
              return (
                <li key={f.path} className="au-port-row" data-testid={`au-give-${f.path}`}>
                  <div className="au-port-row__name"><code>{f.else ? t('automations.paths.elseShort') : f.rejected ? t('automations.ask.rejectedPort') : f.label || f.path}</code><FieldChips f={f} /></div>
                  {to.length > 0 && <p className="dk-hint">{t('automations.step.goesTo', { steps: to.map((l) => `${titleOf(l.to)} › ${l.input}`).join(', ') })}</p>}
                </li>
              )
            })}
          </ul>
        </section>
      )}

      <AskSettings step={step} ctx={ctx} update={update} />

      {!k.local && step.kind !== 'start' && !ctx.simple && (
        <details className="au-insp-sec au-mini-adv" open={adv} onToggle={(e) => setAdv(e.currentTarget.open)}>
          <summary>{t('automations.advanced')}</summary>
          <div className="aj-row2">
            <div className="dk-field aj-time">
              <label className="dk-label" htmlFor={`au-tl-${step.id}`}>{t('automations.step.timeLimit')}</label>
              <DurationSelect id={`au-tl-${step.id}`} value={step.time_limit_seconds} choices={STEP_LIMITS} fallback={900}
                onChange={(v) => update({ time_limit_seconds: v })} />
            </div>
            <div className="dk-field aj-time">
              <label className="dk-label" htmlFor={`au-rt-${step.id}`}>{t('automations.step.retries')}</label>
              <span className="dk-select-wrap">
                <select id={`au-rt-${step.id}`} className="dk-select" value={step.retry?.attempts || 0}
                  onChange={(e) => {
                    const attempts = Number(e.target.value) || 0
                    update({ retry: attempts ? { attempts, backoff_seconds: step.retry?.backoff_seconds || 30 } : undefined })
                  }}>
                  {[...new Set([...retryChoices(ctx.catalog), step.retry?.attempts || 0])].map((n) => <option key={n} value={n}>{n ? t('automations.step.retryTimes', { count: n }) : t('automations.step.retryNone')}</option>)}
                </select>
              </span>
            </div>
          </div>
        </details>
      )}

      {onTest && !k.local && step.kind !== 'start' && (
        <section className="au-insp-sec" data-testid="au-test-step">
          <Button size="sm" icon="play" busy={testing} onClick={onTest} data-testid="au-test-step-run">{t('automations.step.test')}</Button>
          <p className="dk-hint">{t('automations.step.testHint')}</p>
          {test?.error && <p className="dk-field-error" role="alert">{test.error}</p>}
          {test?.result && (
            <pre className="au-code au-test-out" tabIndex={0} data-testid="au-test-result">{JSON.stringify(test.result.outputs || {}, null, 2)}</pre>
          )}
          {test?.result?.skip?.length > 0 && <p className="dk-hint">{t('automations.step.testSkip', { paths: test.result.skip.join(', ') })}</p>}
        </section>
      )}

      {k.removable !== false && !ctx.simple && (
        <div className="au-insp-foot">
          <Button size="sm" variant="danger-ghost" icon="trash" data-testid="au-remove-step" onClick={() => {
            onChange(removeStep(doc, step.id))
            onSelect('')
          }}>{t('automations.step.remove')}</Button>
        </div>
      )}
    </div>
  )
}
