/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Callout } from '../ui'
import './host-access.css'

// The registry hosts an add-on asks to set credentials for. A person approves
// the hosts by name, not only the operation that writes them.
export default function CredentialHosts({ hosts, testId = 'hostaccess-credential-hosts' }) {
  const { t } = useTranslation('addons')
  if (!hosts || hosts.length === 0) return null
  return (
    <Callout tone="warn" icon="shield" testId={testId} title={t('hostAccess.credentialHosts.title')}>
      <p>{t('hostAccess.credentialHosts.body')}</p>
      <ul className="ha-hosts">
        {hosts.map(h => <li key={h} className="ha-host dk-mono">{h}</li>)}
      </ul>
    </Callout>
  )
}
