/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { asksFor } from '../../addons/delegationCalls'
import { addonHref } from '../../utils/addonSettings'
import { SETUP_PROMPT_EVENT, forgetSetupPrompt, setupPrompts } from '../../utils/setupPrompt'
import { localizedText } from './addonState'

// After an install: an add-on that works for a person does nothing until they
// say what it may use, so say where that is. Nothing is chosen for them.
export default function SetupPrompt({ apps }) {
  const { t, i18n } = useTranslation('addons')
  const [ids, setIds] = useState(setupPrompts)
  useEffect(() => {
    const read = () => setIds(setupPrompts())
    window.addEventListener(SETUP_PROMPT_EVENT, read)
    return () => window.removeEventListener(SETUP_PROMPT_EVENT, read)
  }, [])
  return ids.map(id => {
    const app = apps.find(a => a.id === id)
    if (!app) return null
    const asks = asksFor(app.delegable, app.reminders)
    if (!(asks.connection || asks.model || asks.agent || asks.conversations || asks.inbox)) return null
    const name = localizedText(app, 'title', i18n.language) || id
    return (
      <Callout
        key={id}
        tone="ok"
        testId="setup-prompt"
        data-app={id}
        title={t(app.enabled ? 'prompt.on' : 'prompt.installed', { name })}
        actions={(
          <>
            <Button size="sm" variant="primary" to={addonHref(id, 'setup')} aria-label={t('card.setUpNamed', { name })}>{t('card.setUp')}</Button>
            <Button size="sm" variant="ghost" onClick={() => forgetSetupPrompt(id)}>{t('prompt.later')}</Button>
          </>
        )}
      >
        {t(asks.agent ? 'prompt.agent' : 'prompt.other')}
      </Callout>
    )
  })
}
