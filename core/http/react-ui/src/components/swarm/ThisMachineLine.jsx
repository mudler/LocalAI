/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useLocalMachine } from '../../hooks/useLocalMachine'
import { runsLocally } from '../../utils/localPlacement'
import { formatBytes } from '../nodes/nodeStatus'
import { thisMachineRow } from './thisMachineRow'
import { cssVars } from '../../utils/modelLedger'
import { NO_VALUE } from '../../utils/nodeTelemetry'
import { Tag } from '../ui'
import Figure from './Figure'
import Icon from '../Icon'

// The frontend itself, as the first row of the workers roster. It is drawn by
// the UI from the host capacity and the loaded models of this process. It is
// not a node of the registry: it cannot be approved, drained or removed, so
// the row has no actions.
//
//   settings  the answer of GET /api/settings, or null while it is not read
//   to        the page with all the readings of this machine, when the roster
//             is the only way to it
export function ThisMachineRowView({ row, runs, to }) {
  const { t } = useTranslation('swarm')
  const { memory, percent, modelCount, modelNames } = row
  const level = percent >= 90 ? ' dk-meter-seg--error' : percent >= 75 ? ' dk-meter-seg--warn' : ''
  const memoryName = t(memory?.kind === 'gpu' ? 'localMachine.gpuMemory' : 'localMachine.memory', { used: memory ? formatBytes(memory.used) : '', total: memory ? formatBytes(memory.total) : '' })
  return (
    <section className="wk-machine-row" data-testid="this-machine-line" aria-label={t('localMachine.name')}>
      <span className="wk-machine-row__icon"><Icon name="server" /></span>
      <div className="wk-machine-row__body">
        <p className="wk-machine-row__title">
          <strong>{to
            ? <Link className="dk-link" to={to} data-testid="this-machine-open">{t('localMachine.name')}</Link>
            : t('localMachine.name')}</strong>
          <Tag title={t('localMachine.host')} testId="this-machine-chip">{t('localMachine.chip')}</Tag>
        </p>
        <p className="wk-machine-row__status" data-testid="this-machine-models" data-idle={modelCount === 0 || undefined}>
          {modelCount === 0 ? t('localMachine.idle') : t('localMachine.loaded', { names: modelNames.join(', ') })}
        </p>
        {runs && (
          <p className="wk-machine-row__hint">
            {t('localMachine.rule')}{' '}
            <Link className="dk-link" to="/app/settings?group=swarm#settings-field-local_inference">{t('eviction.change')}</Link>
          </p>
        )}
      </div>
      <span className="wk-machine-row__mem" data-testid="this-machine-memory">
        <Figure
          label={t('table.memoryShort')} value={memory ? `${formatBytes(memory.used)} / ${formatBytes(memory.total)}` : NO_VALUE}
          sub={memory ? '' : t('localMachine.noReading')}
        />
        <span
          className="dk-meter wk-meter"
          {...(memory ? { role: 'img', 'aria-label': memoryName } : { 'aria-hidden': true })}
        >
          {memory && <span className={`dk-meter-seg${level}`} style={cssVars({ '--dk-w': `${percent}%` })} />}
        </span>
      </span>
    </section>
  )
}

export default function ThisMachineLine({ settings, to }) {
  const machine = useLocalMachine()
  const row = thisMachineRow({ resources: machine.resources, rows: machine.rows })
  return <ThisMachineRowView row={row} runs={runsLocally(settings)} to={to} />
}
