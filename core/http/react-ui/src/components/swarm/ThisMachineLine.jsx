/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useLocalMachine } from '../../hooks/useLocalMachine'
import { ownModels, runsLocally } from '../../utils/localPlacement'
import Icon from '../Icon'

// The frontend itself, in the list of the workers. It is not a worker: it has
// no row in the registry, nothing can be done to it from here, and it runs a
// model only when no worker can (local_inference: auto). So it is one line
// that says what it runs now, and it is absent when the frontend never runs a
// model.
//
//   settings  the answer of GET /api/settings, or null while it is not read
export default function ThisMachineLine({ settings }) {
  const { t } = useTranslation('swarm')
  const on = runsLocally(settings)
  const machine = useLocalMachine({ withResources: false, enabled: on })
  if (!on) return null
  const count = machine.state === 'loaded' ? ownModels(machine.rows).length : null
  return (
    <p className="wk-machine-line" data-testid="this-machine-line">
      <Icon name="server" />
      <span>
        <strong>{t('localMachine.name')}</strong>{' '}
        {count !== null && (count === 0 ? t('localMachine.idle') : t('localMachine.running', { count }))}{' '}
        {t('localMachine.rule')}{' '}
        <Link className="dk-link" to="/app/settings?group=swarm#settings-field-local_inference">{t('eviction.change')}</Link>
      </span>
    </p>
  )
}
