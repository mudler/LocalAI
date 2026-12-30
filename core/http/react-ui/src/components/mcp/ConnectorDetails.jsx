/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import OAuthConnection from '../connectors/OAuthConnection'
import Icon from '../Icon'
import { Button, Callout, SearchField, SidePane, Switch } from '../ui'
import { filterTools, mcpAddress, mcpTarget, sentence, testedWhen as when } from '../../utils/chatMCP'
import { CommandOutput, StateChip, ToolList } from './ConnectorBits'

// The details of one connector in the shared side pane (docked beside the list
// from 1280 px, over the page below, a bottom sheet on a phone): its switches,
// the last test with the reason when it failed, the tools it offers, how it
// connects and what is saved for it. Remove is at the foot, apart from the
// actions that keep it.
export default function ConnectorDetails({ c, oauth, state, check, testing, busy, onClose, onToggle, onChatAccess, onTest, onEdit, onReauth, onRemove, pluginName = '' }) {
  const { t, i18n } = useTranslation('chats')
  const [query, setQuery] = useState('')
  const stdio = c.transport === 'stdio'
  const tested = when(check?.at, i18n.language)
  const added = c.created ? when(Date.parse(c.created), i18n.language) : null
  const tools = check?.ok ? check.tools : null
  const shown = tools ? filterTools(tools, query) : []
  const hiddenQuery = !stdio && /\?/.test(c.url || '')
  const switchId = `mcp-use-${c.id}`
  // A connector of a plugin is read only: the plugin keeps it (see ConnectorRow).
  const owned = Boolean(c.plugin_install)
  const plugin = pluginName || c.plugin_server || ''

  return (
    <SidePane
      open
      wide
      title={c.name}
      onClose={onClose}
      testId="mcp-details"
      className="mcp-details"
      meta={<><StateChip state={state} /><span className="mcp-details__host" title={mcpTarget(c)}>{mcpTarget(c)}</span></>}
      footer={(
        <div className="mcp-details__foot">
          {!owned && <Button size="sm" variant="danger-ghost" icon="trash" onClick={() => onRemove(c)} data-testid="mcp-details-remove">{t('mcpPage.actions.remove')}</Button>}
          <span className="mcp-details__grow" />
          {!owned && <Button size="sm" variant="ghost" icon="pencil" onClick={() => onEdit(c)}>{t('mcpPage.actions.edit')}</Button>}
          <Button size="sm" variant="primary" icon="refresh" busy={testing} disabled={Boolean(c.oauth && c.oauth.state !== 'connected')} onClick={() => onTest(c)} data-testid="mcp-details-test">
            {testing ? t('mcpPage.actions.testing') : t('mcpPage.actions.test')}
          </Button>
        </div>
      )}
    >
      <div className="mcp-details__body">
        {owned && (
          <Callout tone="info" icon="puzzle" title={t('mcpPage.plugin.title', { name: plugin })} testId="mcp-details-plugin"
            actions={<Button size="sm" iconEnd="arrow-right" to={`/app/addons?tab=plugins&view=installed&install=${encodeURIComponent(c.plugin_install)}`} data-testid="mcp-details-plugin-link">{t('mcpPage.plugin.manage')}</Button>}>
            {t('mcpPage.plugin.body')}
          </Callout>
        )}
        {c.oauth && <OAuthConnection binding={c} starting={oauth.starting === c.id} disabled={busy || oauth.disconnecting}
          onConnect={oauth.connect} onDisconnect={oauth.setLeaving} />}
        <div className="mcp-use">
          <span className="mcp-use__label" id={`${switchId}-enabled`}>{t('mcpPage.row.toggle', { name: c.name })}</span>
          <Switch checked={c.enabled} disabled={busy || owned || Boolean(c.oauth && !c.enabled && c.oauth.state !== 'connected')} onChange={(on) => onToggle(c, on)} labelledBy={`${switchId}-enabled`} testId="mcp-details-switch" />
        </div>
        <div className="mcp-use">
          <div className="mcp-use__text">
            <span className="mcp-use__label" id={`${switchId}-label`}>{t('mcpPage.details.use')}</span>
            <span className="mcp-use__help" id={`${switchId}-help`}>{t('mcpPage.details.useHelp')}</span>
          </div>
          <Switch checked={!c.agents_only} disabled={busy || owned} onChange={on => onChatAccess(c, on)}
            labelledBy={`${switchId}-label`} describedBy={`${switchId}-help`} testId="mcp-details-chats" />
        </div>

        <section className="mcp-section" aria-labelledby="mcp-sec-check">
          <h3 className="mcp-section__title" id="mcp-sec-check">{t('mcpPage.details.lastCheck')}</h3>
          {!check && <p className="mcp-section__text">{t('mcpPage.details.never')}</p>}
          {check?.ok && (
            <p className="mcp-section__text mcp-check-ok" title={tested.exact}>
              <Icon name="check-circle" aria-hidden="true" /> {t('mcpPage.details.okAt', { when: tested.label })}
            </p>
          )}
          {check && !check.ok && (
            <Callout
              tone={state === 'auth' ? 'warn' : 'error'}
              icon={state === 'auth' ? 'key' : undefined}
              title={state === 'auth' ? t('mcpPage.details.authTitle') : t('mcpPage.details.errorTitle')}
              testId="mcp-details-error"
              actions={state === 'auth' && !stdio && !owned && !c.oauth ? <Button size="sm" onClick={() => onReauth(c)}>{t('mcpPage.actions.reauth')}</Button> : null}
            >
              <span className="mcp-reason">{sentence(check.error)}</span>{' '}
              <span className="mcp-quiet" title={tested.exact}>{t('mcpPage.details.testedAt', { when: tested.label })}</span>
            </Callout>
          )}
          {check && !check.ok && check.output && <CommandOutput text={check.output} />}
        </section>

        <section className="mcp-section" aria-labelledby="mcp-sec-tools">
          <h3 className="mcp-section__title" id="mcp-sec-tools">
            {t('mcpPage.details.tools')}
            {tools && <span className="dk-badge dk-badge--count">{tools.length}</span>}
          </h3>
          {!tools && <p className="mcp-section__text">{t('mcpPage.details.toolsUnknown')}</p>}
          {tools && tools.length === 0 && <p className="mcp-section__text">{t('mcpPage.details.toolsNone')}</p>}
          {tools && tools.length > 5 && (
            <SearchField value={query} onChange={setQuery} label={t('mcpPage.details.toolsSearch')} className="mcp-tools-search" testId="mcp-tools-search" />
          )}
          {tools && tools.length > 0 && shown.length === 0 && (
            <p className="mcp-section__text">{t('mcpPage.details.noToolMatch', { query: query.trim() })}</p>
          )}
          {shown.length > 0 && <ToolList tools={shown} />}
        </section>

        <section className="mcp-section" aria-labelledby="mcp-sec-conn">
          <h3 className="mcp-section__title" id="mcp-sec-conn">{t('mcpPage.details.connection')}</h3>
          <dl className="mcp-kv">
            <dt>{t('mcpPage.details.kind')}</dt>
            <dd>{stdio ? t('mcpPage.sheet.local') : t('mcpPage.sheet.remote')}</dd>
            <dt>{stdio ? t('mcpPage.details.command') : t('mcpPage.details.address')}</dt>
            <dd className="mcp-mono" data-testid="mcp-details-address">{mcpAddress(c)}</dd>
            {added?.label && (<><dt>{t('mcpPage.details.added')}</dt><dd title={added.exact}>{added.label}</dd></>)}
          </dl>
          {hiddenQuery && <p className="dk-hint">{t('mcpPage.details.queryHidden')}</p>}
        </section>

        <section className="mcp-section" aria-labelledby="mcp-sec-auth">
          <h3 className="mcp-section__title" id="mcp-sec-auth">{t('mcpPage.details.signIn')}</h3>
          <dl className="mcp-kv">
            {c.oauth ? (
              <><dt>{t('mcpPage.details.kind')}</dt><dd>OAuth 2.0</dd></>
            ) : stdio ? (
              <><dt>{t('mcpPage.details.env')}</dt><dd>{c.has_env ? t('mcpPage.details.saved') : t('mcpPage.details.none')}</dd></>
            ) : (
              <>
                <dt>{t('mcpPage.details.token')}</dt><dd>{c.has_token ? t('mcpPage.details.saved') : t('mcpPage.details.none')}</dd>
                <dt>{t('mcpPage.details.headers')}</dt><dd>{c.has_headers ? t('mcpPage.details.saved') : t('mcpPage.details.none')}</dd>
              </>
            )}
          </dl>
          <p className="mcp-note"><Icon name="lock" aria-hidden="true" />{t('mcpPage.details.encrypted')}</p>
        </section>
      </div>
    </SidePane>
  )
}
