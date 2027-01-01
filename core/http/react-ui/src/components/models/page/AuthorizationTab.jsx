// SPDX-License-Identifier: MIT
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useLocation } from 'react-router-dom'
import { fromState } from '../../../utils/editorNav'
import { modelsApi } from '../../../utils/api'
// eslint-disable-next-line no-unused-vars
import { Button } from '../../ui'

function parseCallback(value, state) {
  const url = new URL(value.trim())
  const q = url.searchParams
  if (url.origin !== 'http://127.0.0.1:1455' || url.pathname !== '/auth/callback' ||
      url.username || url.password || url.hash || q.get('state') !== state ||
      ['state', 'code', 'client_id', 'iss', 'error'].some(k => q.getAll(k).length > 1) ||
      (!q.get('code') && !q.has('error'))) throw new Error()
  return {
    state, client_id: q.get('client_id'), iss: q.get('iss'),
    code: q.has('error') ? '' : q.get('code'),
  }
}

export default function AuthorizationTab({ model }) {
  const { t } = useTranslation('models', { keyPrefix: 'page.authorization' })
  const location = useLocation()
  const [status, setStatus] = useState(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [login, setLogin] = useState(null)

  useEffect(() => {
    let live = true
    modelsApi.authorization(model)
      .then(result => { if (live) setStatus(result) })
      .catch(() => { if (live) setError('failed') })
      .finally(() => { if (live) setBusy(false) })
    return () => { live = false }
  }, [model])

  async function change(action, callback) {
    setBusy(true)
    setError('')
    // Open synchronously while the click still carries user activation.
    const tab = action === 'start' && window.open('about:blank', '_blank')
    if (tab) tab.opener = null
    try {
      const result = await modelsApi.authorize(model, { action, ...callback })
      if (action === 'start') {
        const destination = new URL(result.url)
        const state = destination.searchParams.get('state')
        if (!state || destination.origin !== 'https://auth.openai.com' || destination.pathname !== '/api/accounts/authorize') throw new Error()
        setLogin({ state, link: tab ? null : destination.href })
        if (tab) tab.location.replace(destination.href)
      } else setStatus(result)
    } catch {
      if (tab) tab.close()
      setError('failed')
    } finally {
      setBusy(false)
    }
  }

  function complete(event) {
    event.preventDefault()
    const field = event.currentTarget.elements.namedItem('callback')
    const value = field.value
    field.value = ''
    try {
      const callback = parseCallback(value, login.state)
      setLogin(null)
      change('complete', callback)
    } catch {
      setError('invalid')
    }
  }

  return (
    <section className="dk-card pad-md modelpage-auth" data-testid="model-authorization" aria-busy={busy}>
      <h3>{t('title')}</h3>
      {error && <p role="alert">{t(error)}</p>}
      {!status && !busy && <Button onClick={() => window.location.reload()}>{t('retry')}</Button>}
      {status && !status.oauth && (
        <>
          <p>{t('disabled')}</p>
          <Button to={`/app/model-editor/${encodeURIComponent(model)}`}
            state={fromState(location, t('title'))} icon="edit">
            {t('page.config.fullEditor', { keyPrefix: '' })}
          </Button>
        </>
      )}
      {status?.oauth === 'openai' && (
        <>
          <p>{t('shared')}</p>
          <p><a className="dk-link" href="https://chatgpt.com/settings/usage" target="_blank" rel="noreferrer">{t('usage')}</a></p>
          {status.revocation_unconfirmed && <p role="alert">{t('revokeFailed')}</p>}
          {status.connected ? (
            <>
              <p role="status">{t('connected')}</p>
              <Button disabled={busy} onClick={() => change('disconnect')}>{t('disconnect')}</Button>
            </>
          ) : login ? (
            <form onSubmit={complete} autoComplete="off">
              {login.link && <Button href={login.link} target="_blank" rel="noreferrer">{t('connect')}</Button>}
              <p id="callback-help">{t('instructions')}</p>
              <label htmlFor="callback">{t('callback')}</label>
              <input id="callback" name="callback" className="dk-input" type="text" inputMode="url"
                aria-describedby="callback-help" autoCapitalize="off" spellCheck={false} required />
              <div className="modelpage-auth-actions">
                <Button variant="primary" type="submit" disabled={busy}>{t('finish')}</Button>
                <Button disabled={busy} onClick={() => { setLogin(null); setError('') }}>{t('cancel')}</Button>
              </div>
            </form>
          ) : (
            <Button variant="primary" disabled={busy} onClick={() => change('start')}>{t('connect')}</Button>
          )}
        </>
      )}
    </section>
  )
}
