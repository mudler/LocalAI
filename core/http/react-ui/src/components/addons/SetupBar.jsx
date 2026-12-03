/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../context/AuthContext'
import { useSetupPage } from '../../hooks/useSetupPage'
import { usePolling } from '../../hooks/usePolling'
import { isSetupSkipped, setupTarget, skipSetup } from '../../utils/setupPage'
import { Button, Callout } from '../ui'

// Above the setup page while the setup is not done: the host's own way out,
// which works also when the add-on's page does not.
export default function SetupBar() {
  const { isAdmin } = useAuth()
  return isAdmin ? <Bar /> : null
}

function Bar() {
  const { t, i18n } = useTranslation('addons')
  const { addonId } = useParams()
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const { setup, refresh } = useSetupPage(true, i18n.language)
  const [, setSkipped] = useState(false)
  const target = setupTarget(setup)
  const here = Boolean(target) && setup.addonId === addonId && (pathname === target || pathname.startsWith(`${target}/`))
  const shown = here && setup.pending === true && !isSetupSkipped(addonId)
  // The page says when it is done; the bar then goes.
  usePolling(refresh, 5000, { enabled: shown, immediate: false })
  if (!shown) return null
  return (
    <Callout
      tone="info" role="note" testId="setup-bar"
      actions={(
        <Button
          size="sm"
          onClick={() => { skipSetup(addonId); setSkipped(true); navigate('/app') }}
        >
          {t('setupPage.skip')}
        </Button>
      )}
    >
      {t('setupPage.bar')}
    </Callout>
  )
}
