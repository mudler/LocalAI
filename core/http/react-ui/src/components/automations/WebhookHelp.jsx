import { useTranslation } from 'react-i18next'
import { Callout } from '../ui'
import { callExample, looksLocal } from '../../utils/automationForm'

// Whether the sender can reach this server, from the address the page was
// opened at.
export function Reach({ origin = window.location.origin }) {
  const { t } = useTranslation('agents')
  if (looksLocal(origin)) {
    return <Callout tone="warn" title={t('automations.reach.localTitle')} testId="au-reach">{t('automations.reach.local')}</Callout>
  }
  return <p className="dk-hint" data-testid="au-reach">{t('automations.reach.public')}</p>
}

// How to set up the chosen caller. url and secret are empty before saving.
export function CallerSetup({ who, url, secret, sample }) {
  const { t } = useTranslation('agents')
  if (who === 'repohook') {
    return (
      <div data-testid="au-setup">
        <ol className="au-steps">
          {[1, 2, 3, 4, 5].map((n) => <li key={n}>{t(`automations.setup.repo${n}`)}</li>)}
        </ol>
        <p className="dk-hint">{t('automations.setup.repoNote')}</p>
      </div>
    )
  }
  return (
    <div data-testid="au-setup">
      <pre className="au-code" tabIndex={0} aria-label={t('automations.setup.example')}><code>
        {callExample(who, url || t('automations.setup.addressLater'), secret || t('automations.setup.yourSecret'), sample)}
      </code></pre>
      {who === 'signed' && <p className="dk-hint">{t('automations.setup.clock')}</p>}
    </div>
  )
}
