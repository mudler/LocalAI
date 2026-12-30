/* eslint-disable no-unused-vars -- JSX imports */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import { Button, Callout } from '../ui'
import { chatMCPConnectorsApi } from '../../utils/api'

// Keep the code in this sheet only. Never navigate to the pasted URL or put
// it in browser history, a saved connector, or a connection test record.
export default function LoopbackSheet({ login, onClose, onConnected }) {
  const { t } = useTranslation('chats', { keyPrefix: 'mcpPage.sheet' })
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const provider = new URL(login.url)
  const redirect = provider.searchParams.get('redirect_uri')
  const complete = async (event) => {
    event.preventDefault()
    if (busy || !value.trim()) return
    if (!redirect || !value.trim().startsWith(redirect + '?')) {
      setError(t('wrongCallback'))
      return
    }
    setBusy(true)
    setError('')
    try {
      await chatMCPConnectorsApi.oauthComplete(login.id, value.trim())
      onConnected()
    } catch (err) {
      setError(err?.message || t('wrongCallback'))
    } finally {
      setValue('')
      setBusy(false)
    }
  }

  return (
    <SideSheet title={t('loopback')} closeLabel={t('close')} pending={busy} onClose={onClose}
      testId="mcp-loopback-sheet" footer={<>
        <Button variant="ghost" disabled={busy} onClick={onClose}>{t('cancel')}</Button>
        <Button variant="primary" type="submit" form="mcp-loopback-form" disabled={!value.trim()} busy={busy}
          data-testid="mcp-loopback-complete">{t('finishLogin')}</Button>
      </>}>
      <form className="mcp-test" id="mcp-loopback-form" onSubmit={complete} autoComplete="off">
        <p>{t('loopbackSteps', { host: provider.host })}</p>
        <Button href={login.url} target="_blank" rel="noopener noreferrer" data-testid="mcp-loopback-open">
          {t('openLogin')}
        </Button>
        <Callout tone="warn">{t('loopbackWarning')}</Callout>
        <div className="dk-field">
          <label className="dk-label" htmlFor="mcp-callback-url">{t('callbackURL')}</label>
          <input id="mcp-callback-url" type="password" className="dk-input dk-input--mono" autoComplete="off"
            spellCheck={false} value={value} placeholder={redirect} aria-describedby="mcp-callback-help"
            onChange={e => { setValue(e.target.value); setError('') }} />
          <p id="mcp-callback-help" className="dk-hint mcp-scope">{redirect}</p>
        </div>
        {error && <Callout role="alert" tone="error">{error}</Callout>}
      </form>
    </SideSheet>
  )
}
