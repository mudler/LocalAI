/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useLocalMachine } from '../../hooks/useLocalMachine'
import { runsLocally } from '../../utils/localPlacement'
import { formatBytes } from '../nodes/nodeStatus'
import { thisMachineRow } from './thisMachineRow'
import Icon from '../Icon'

// The frontend itself, as the first row of the workers roster. It is drawn by
// the UI from the host capacity and the loaded models of this process. It is
// not a node of the registry: it cannot be approved, drained or removed, so
// the row has no actions.
//
//   settings  the answer of GET /api/settings, or null while it is not read
//   machine   the reading of useLocalMachine(), for a test or a caller that
//             already holds it; read here when absent
export function ThisMachineRowView({ row, runs }) {
  const { t } = useTranslation('swarm')
  const { memory, modelCount, modelNames } = row
  const memoryText = memory
    ? t(memory.kind === 'gpu' ? 'localMachine.gpuMemory' : 'localMachine.memory', { used: formatBytes(memory.used), total: formatBytes(memory.total) })
    : t('localMachine.noReading')
  return (
    <section className="wk-machine-row" data-testid="this-machine-line" aria-label={t('localMachine.name')}>
      <Icon name="server" />
      <div className="wk-machine-row__body">
        <p className="wk-machine-row__title">
          <strong>{t('localMachine.name')}</strong>{' '}
          <span className="wk-machine-row__host">{t('localMachine.host')}</span>
        </p>
        <p className="wk-machine-row__meta">
          <span data-testid="this-machine-models">
            {modelCount === 0 ? t('localMachine.idle') : t('localMachine.running', { count: modelCount })}
          </span>
          {modelNames.length > 0 && <span className="wk-machine-row__names">{modelNames.join(', ')}</span>}
          <span data-testid="this-machine-memory">{memoryText}</span>
        </p>
        {runs && (
          <p className="wk-machine-row__meta">
            {t('localMachine.rule')}{' '}
            <Link className="dk-link" to="/app/settings?group=swarm#settings-field-local_inference">{t('eviction.change')}</Link>
          </p>
        )}
      </div>
    </section>
  )
}

export default function ThisMachineLine({ settings }) {
  const machine = useLocalMachine()
  const row = thisMachineRow({ resources: machine.resources, rows: machine.rows })
  return <ThisMachineRowView row={row} runs={runsLocally(settings)} />
}
