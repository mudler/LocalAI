/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, Segmented } from '../ui'
import { runsFieldState } from '../../utils/agentRunsLimit'

// The Runs at once field of the agent editor: how many runs of this agent may
// go at the same time, whatever starts them (chats, triggers, add-ons). It is
// optional: no value means no extra limit. Extra runs wait in line.
//
//   value   the limit as a number, 0 or undefined for no extra limit
//   saved   the limit as saved, to tell a limit the server lowered
//   server  the most the server allows (0 when it does not say)
export default function AgentRuns({ value, saved, server, onChange }) {
  const { t } = useTranslation('agents')
  const id = useId()
  const st = runsFieldState({ value, saved, server })
  const set = (n) => onChange(Math.max(1, server > 0 ? Math.min(n, server) : n))
  const typed = (raw) => {
    const n = parseInt(raw.replace(/\D/g, ''), 10)
    // Typing may pass the server limit: the field says so and the save is held.
    onChange(Number.isFinite(n) ? Math.max(1, n) : 1)
  }
  return (
    <div className="ag-runs" data-testid="agent-runs" data-state={st.state}>
      <label className="form-label" htmlFor={id}>{t('create.runs.label')}</label>
      <div className="ag-runs__ctl">
        <Segmented
          mode="radio"
          label={t('create.runs.label')}
          value={st.limited ? 'max' : 'none'}
          options={[{ id: 'none', label: t('create.runs.none') }, { id: 'max', label: t('create.runs.max') }]}
          onChange={(v) => onChange(v === 'none' ? 0 : (server > 0 ? Math.min(2, server) : 2))}
          itemTestId="agent-runs-"
        />
        {st.limited && (
          <span className="ag-runs__step" data-error={st.state === 'over' || undefined}>
            <Button variant="ghost" size="sm" icon="minus" aria-label={t('create.runs.fewer')} disabled={value <= 1} onClick={() => set(value - 1)} data-testid="agent-runs-fewer" />
            <input id={id} className="ag-runs__num" inputMode="numeric" value={value} aria-label={t('create.runs.label')} aria-invalid={st.state === 'over' || undefined}
              onChange={(e) => typed(e.target.value)} data-testid="agent-runs-number" />
            <Button variant="ghost" size="sm" icon="plus" aria-label={t('create.runs.more')} disabled={server > 0 && value >= server} onClick={() => set(value + 1)} data-testid="agent-runs-more" />
            <span className="ag-runs__unit">{t('create.runs.unit')}</span>
          </span>
        )}
      </div>
      <p className="ag-note">
        {t('create.runs.help')}{' '}
        {server > 0 && <strong>{t('create.runs.cap', { count: server })}</strong>}
      </p>
      {st.state === 'none' && server > 0 && <p className="ag-note" data-testid="agent-runs-none">{t('create.runs.noneHelp', { count: server })}</p>}
      {st.state === 'max' && <p className="ag-note" data-testid="agent-runs-atmax">{t('create.runs.atMax', { count: server })}</p>}
      {st.state === 'over' && <p className="ag-runs__err" role="alert" data-testid="agent-runs-over">{t('create.runs.over', { count: server })}</p>}
      {st.state === 'lowered' && (
        <Callout tone="warn" title={t('create.runs.loweredTitle', { count: server })} testId="agent-runs-lowered"
          actions={<Button size="sm" onClick={() => onChange(server)} data-testid="agent-runs-set-server">{t('create.runs.setTo', { count: server })}</Button>}>
          {t('create.runs.loweredBody', { saved, count: server })}
        </Callout>
      )}
      <p className="ag-note">{t('create.runs.waitHelp', { count: 10 })}</p>
    </div>
  )
}
