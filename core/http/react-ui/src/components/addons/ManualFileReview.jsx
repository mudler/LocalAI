/* eslint-disable no-unused-vars -- JSX component references */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, Switch } from '../ui'

// The operations bound to the credential hosts (contract.CredentialSetOps):
// the server takes the hosts with any of them, and only then.
const HOST_BOUND_OPS = ['credentials.set', 'p2p.relays.credential.set', 'p2p.relays.set']

export default function ManualFileReview({ review, act, dismiss, busy }) {
  const { t } = useTranslation('addons')
  const [ops, setOps] = useState([])
  const [consent, setConsent] = useState(false)
  const toggle = (op, on) => { setConsent(false); setOps(old => on ? [...old, op] : old.filter(v => v !== op)) }
  const { state, required = [], optional = [], credentialHosts = [] } = review
  if (!['review', 'permissions'].includes(state)) {
    return <Callout role="status" actions={<Button onClick={state === 'unknown' ? () => act('status') : dismiss}>{state === 'unknown' ? t('actions.checkStatus') : t('catalog.close')}</Button>}>
      {t(({ installed: 'manual.installed', cancelled: 'manual.cancelled', unknown: 'manual.unknown', missing: 'manual.missing' })[state] || 'manual.stale')}
    </Callout>
  }
  return <Callout tone="warn" title={t('manual.title')}>
    <p>{review.reason === 'unknown_authority'
      ? t('manual.unknownAuthority', { defaultValue: 'The file signature matches its contents, but the publisher and log entry could not be verified. Allow only this file?' })
      : t('manual.question')}</p>
    <p>{t('manual.metadata')}: {review.addonId.slice(0, 64)} · {review.version.slice(0, 64)}</p>
    <p>SHA-256: <code>{review.digest}</code></p>
    <p>{t('manual.expires')}: {new Date(review.expires).toLocaleString()}</p>
    {state === 'permissions' && <>
      {[...required, ...optional].map(op => <p key={op}><Switch label={op} checked={ops.includes(op)} onChange={on => toggle(op, on)} disabled={busy} /> {op} ({required.includes(op) ? t('manual.required') : t('manual.optional')})</p>)}
      {credentialHosts.length > 0 && <p>{t('manual.hosts')}: {credentialHosts.join(', ')}</p>}
      <p><Switch label={t('manual.approve')} checked={consent} disabled={busy} onChange={setConsent} /> {t('manual.approve')}</p>
    </>}
    <Button disabled={busy} onClick={() => act('cancel')}>{t('manual.cancel')}</Button>
    {state === 'review' ? <Button disabled={busy} onClick={() => act('allow')}>{t('manual.allow')}</Button> :
      <Button disabled={busy || !consent || !required.every(op => ops.includes(op))} onClick={() => act('commit', { digest: review.digest, operations: ops, credentialHosts: ops.some(op => HOST_BOUND_OPS.includes(op)) ? credentialHosts : [], confirmInstall: true })}>{t('manual.install')}</Button>}
  </Callout>
}
