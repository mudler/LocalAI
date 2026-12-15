/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, LoadError, SkeletonRows, StatusChip, Tag } from '../../ui'
import { hostGrantsApi } from '../../../utils/addonsClient'
import { agentName, bindingName } from '../../../addons/delegationModel'
import HostAccessCard from '../HostAccessCard'
import { describeError, lockWords } from '../errors'
import { bindingOf, list, reminderChoice } from './words'

// "What it may do": what the person allowed it in their name, beside what the
// server lets it do at all (for administrators). The person's own choices are
// changed on Your setup; the server's apply at once here.
export default function PermissionsTab({ app, setup, grants, isAdmin, onSetup }) {
  const { t } = useTranslation('addons')
  return (
    <div className="ao-permissions" data-testid="addon-permissions">
      <Callout tone="info">{t('permissions.plain')}</Callout>
      <div className="ao-permissions__cols">
        {setup.anyAsk && <ForYou app={app} setup={setup} onSetup={onSetup} />}
        {isAdmin && <OnServer app={app} grants={grants} />}
      </div>
    </div>
  )
}

function ForYou({ app, setup, onSetup }) {
  const { t, i18n } = useTranslation('addons')
  const { view, asks, status } = setup
  if (status === 'loading') return <section className="ao-box"><SkeletonRows count={3} label={t('setup.loading')} /></section>
  if (status === 'error') return <LoadError title={t('setup.loadFailed')} error={setup.loadError} onRetry={setup.retry} />
  const kept = (view.delegatedAgents || []).filter(a => !a.agentGone)
  const agents = list(kept.map(a => agentName(view, a.agent)), i18n.language)
  const connection = reminderChoice(asks.reminderConnection, view.connectionsRemindersOnly)
  const inbox = reminderChoice(asks.reminderInbox, view.inboxRemindersOnly)
  const rows = [
    asks.agent && { id: 'agents', title: t(asks.run ? 'permissions.runAgents' : 'permissions.useAgents'), text: agents, on: kept.length > 0 },
    asks.connection && { id: 'binding', title: t(connection ? 'permissions.reminders' : 'permissions.message'), text: bindingName(bindingOf(view, view.binding)), on: Boolean(view.binding), resave: connection === 'resave' },
    asks.model && { id: 'model', title: t('delegation.model'), text: view.model, on: Boolean(view.model) },
    asks.conversations && { id: 'conversations', title: t('rail.conversations'), text: t('rail.conversationsNote'), on: view.conversations },
    asks.inbox && { id: 'inbox', title: t(inbox ? 'rail.inboxReminders' : 'rail.inbox'), text: t('rail.inboxNote'), on: view.inbox, resave: inbox === 'resave' },
    asks.toolCalls && { id: 'toolCalls', title: t('setup.toolCalls'), text: t('rail.toolCalls'), on: view.toolCalls, widens: true },
  ].filter(Boolean)
  return (
    <section className="ao-box" aria-labelledby="ao-perm-you" data-testid="permissions-you" data-app={app.id}>
      <header className="ao-box__head">
        <div>
          <h3 id="ao-perm-you" className="ao-box__title">{t('permissions.you')}</h3>
          <p className="ao-note">{t('permissions.youNote')}</p>
        </div>
        <Button size="sm" icon="sliders" onClick={onSetup}>{t('permissions.change')}</Button>
      </header>
      <ul className="ao-rows">
        {rows.map(r => {
          // A choice made for reminders only is not one for the add-on.
          const resave = r.on && r.resave
          return (
            <li key={r.id} className="ao-row" data-permission={r.id} data-on={r.on && !resave ? 'true' : 'false'}>
              <span className="ao-row__text">
                <span className="ao-row__name">{r.title}{r.widens && <Tag tone="warn" icon="shield">{t('setup.widens')}</Tag>}</span>
                {r.on && r.text && <span className="ao-note">{r.text}</span>}
                {resave && <span className="ao-note ao-warn-text">{t('rail.remindersOnly')}</span>}
              </span>
              <StatusChip tone={resave ? 'warn' : r.on ? 'ok' : 'idle'} label={t(resave ? 'permissions.remindersOnly' : r.on ? 'permissions.allowed' : 'setup.off')} />
            </li>
          )
        })}
      </ul>
    </section>
  )
}

function OnServer({ app, grants }) {
  const { t } = useTranslation('addons')
  const [error, setError] = useState('')
  if (grants.status === 'loading') return <section className="ao-box"><SkeletonRows count={3} label={t('hostAccess.loadingPage')} /></section>
  if (grants.status === 'error') {
    return (
      <LoadError title={t('hostAccess.loadError')} testId="hostaccess-load-error" nothingChanged={false} onRetry={grants.reload}>
        {describeError(grants.error, t)}
      </LoadError>
    )
  }
  const addon = grants.data?.addons.find(a => a.id === app.id)
  const run = async (fn) => {
    setError('')
    const { error: failed } = await grants.mutate(fn)
    if (failed) setError(describeError(failed, t))
    return !failed
  }
  return (
    <section className="ao-permissions__server" data-testid="permissions-server">
      {grants.data?.locked && <Callout tone="info" testId="host-locked">{lockWords(grants.data.lockedReason, t)}</Callout>}
      {error && <Callout tone="error" role="alert" testId="host-notice">{error}</Callout>}
      {addon
        ? <HostAccessCard addon={addon} grants={grants} api={hostGrantsApi} run={run} heading={t('permissions.server')} />
        : <div className="ao-box"><h3 className="ao-box__title">{t('permissions.server')}</h3><p className="ao-note">{t('hostAccess.asksNothing')}</p></div>}
    </section>
  )
}
