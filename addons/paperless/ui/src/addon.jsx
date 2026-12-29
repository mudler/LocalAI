/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { RouteProvider } from 'react-router-dom'
import { registerLocales } from '../../../internal/host-compat/src/i18n.js'
import ConnectorPage from '../../../internal/connector-ui/src/ConnectorPage'
import { connectorsApi } from '../../../internal/connector-ui/src/api'
import { Field, Notice, TextInput } from '../../../internal/connector-ui/src/controls'
import en from './i18n/paperless.en.json'
import it from './i18n/paperless.it.json'
import es from './i18n/paperless.es.json'
import de from './i18n/paperless.de.json'
import fr from './i18n/paperless.fr.json'
import zh from './i18n/paperless.zh-CN.json'
import id from './i18n/paperless.id.json'
import ko from './i18n/paperless.ko.json'
import tr from './i18n/paperless.tr.json'
import pt from './i18n/paperless.pt-BR.json'
import bn from './i18n/paperless.bn.json'
import { extraBody, extraForm, extraValid, followName, isPlainHttp, paperlessSecret, serverIssue, tokenProblem } from './server'
import './paperless.css'

// The words of the page, in every language of the web UI; a key a language lacks reads in English.
registerLocales({ paperless: { en, it, es, de, fr, 'zh-CN': zh, id, ko, tr, 'pt-BR': pt, bn } })

// The API token. It is typed only to replace it.
function PaperlessToken({ form, setForm, t }) {
  const problem = tokenProblem(form)
  return (
    <Field label={t('token')} hint={t('tokenHelp')} error={problem ? t(problem) : undefined}>
      {(p) => (
        <TextInput {...p} mono type="password" autoComplete="off" data-testid="paperless-token" value={form.token || ''} required={!form.id}
          placeholder={form.id ? t('tokenSaved') : ''}
          onChange={(e) => setForm({ ...form, token: e.target.value })} />
      )}
    </Field>
  )
}

// The server of this connection. The host refuses any other address before
// the add-on is called. A self-signed certificate is not supported, so there
// is no fingerprint field.
function PaperlessFields({ form, setForm, t }) {
  const issue = serverIssue(form.server_text)
  const change = (text) => setForm({ ...form, server_text: text, name: followName(form.name, form.server_text, text) })
  return (
    <>
      <Field label={t('server')} hint={t('serverHelp')} error={issue ? t(issue) : undefined}>
        {(p) => (
          <TextInput {...p} mono type="url" autoComplete="off" data-testid="paperless-server" value={form.server_text || ''}
            placeholder="https://paperless.example" required onChange={(e) => change(e.target.value)} />
        )}
      </Field>
      {isPlainHttp(form.server_text) && <Notice tone="warn" role="note" testId="paperless-http-note" className="pl-note">{t('httpNote')}</Notice>}
    </>
  )
}

// What the connection does not do, always shown; and how to get the token,
// open while there is no connection yet.
function Help({ t }) {
  const [open, setOpen] = useState(null)
  useEffect(() => {
    let live = true
    connectorsApi.list().then((r) => { if (live && open === null) setOpen(!(r.connectors || []).some((c) => c.kind === 'paperless')) }).catch(() => {})
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- runs once; the person's own toggle wins afterwards
  }, [])
  return (
    <div className="pl-help">
      <p className="cn-muted" data-testid="paperless-limits">{t('limits')}</p>
      <details className="cn-help" data-testid="paperless-setup" open={open === true} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>{t('setup.title')}</summary>
        <ol>
          <li>{t('setup.step1')}</li>
          <li>{t('setup.step2')}</li>
          <li>{t('setup.step3')}</li>
          <li>{t('setup.step4')}</li>
        </ol>
        <p className="cn-muted">{t('setup.account')}</p>
      </details>
    </div>
  )
}

function RowInfo({ c, t }) {
  const servers = c.resources || []
  return <span className="cn-muted" data-testid="paperless-row-server">{servers.length === 0 ? t('noServer') : t('serverOf', { server: servers[0] })}</span>
}

export function createPaperless() {
  function Component({ page, path, search }) {
    if (page !== 'paperless') return null
    return (
      <RouteProvider value={{ page, path: path || '', search: search || '' }}>
        <ConnectorPage kind="paperless" ns="paperless" testId="paperless-page" TokenFields={PaperlessToken} tokenOf={paperlessSecret} messaging={false}
          ExtraFields={PaperlessFields} extraBody={extraBody} extraForm={extraForm} extraValid={extraValid}
          Help={Help} RowInfo={RowInfo} />
      </RouteProvider>
    )
  }
  return { Component, components: {}, chatActions: [], dispose() {} }
}
