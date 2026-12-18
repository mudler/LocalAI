/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import ActionMenu from '../../ActionMenu'
import { Button, Callout, Tag } from '../../ui'
import { monogram } from '../addonState'
import { addonTool, agentName, emptyRoles, keyWords, missingAddonGrant, runTools } from '../../../addons/delegationModel'
import FollowOffer from './FollowOffer'

// One agent the add-on may use: who it is, what it needs and has, and the way
// to its tools. An empty one is the choice of an agent. When the add-on
// declares roles, the card names the roles the agent has, in the add-on's
// words.
export default function AgentCard({ app, setup, row, number, onTools, onNavigate }) {
  const { t, i18n } = useTranslation('addons')
  const id = useId()
  const [changing, setChanging] = useState(false)
  const { asks, view, busy } = setup
  const read = setup.choices[row.agent]
  const was = setup.stored(row.agent)
  const name = row.agent ? agentName(view, row.agent) : ''
  const several = setup.draft.agents.length > 1
  const options = (view.agents || []).filter(a => a.id === row.agent || !setup.picks.some(p => p.agent === a.id))
  const limit = (view.agents || []).find(a => a.id === row.agent)?.runsAtOnce || 0
  const toolsChanged = was?.reconfirm ? was.toolsChanged || [] : []
  const declared = view.roles || []
  const roles = (row.roles || []).map(r => declared.find(d => d.id === r)).filter(Boolean)
  const free = emptyRoles(declared, setup.draft.agents)
  const title = (r) => keyWords(r, 'title', i18n.language)
  const [main, ...also] = roles
  const label = (main && t('setup.agentFor', { role: title(main) })) || (several
    ? t(asks.run ? 'delegation.agentNumbered' : 'delegation.agentToolsOfNumbered', { number })
    : t(asks.run ? 'delegation.agent' : 'delegation.agentToolsOf'))
  const select = (
    <div className="ao-field">
      <label htmlFor={id}>{label}</label>
      <span className="dk-select-wrap">
        <select id={id} className="dk-select" value={row.agent} disabled={busy} onChange={(e) => { setChanging(false); setup.pickAgent(row.key, e.target.value) }} data-testid="delegation-agent">
          <option value="">{t('delegation.none')}</option>
          {options.map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}
        </select>
      </span>
    </div>
  )

  if (!row.agent) {
    return (
      <div className="ao-agent ao-agent--empty" data-testid="delegation-agent-block">
        {select}
        {(several || row.extra) && <Button variant="ghost" size="sm" disabled={busy} onClick={() => setup.removeAgent(row.key)} data-testid="delegation-remove-agent">{t('delegation.removeAgent')}</Button>}
      </div>
    )
  }

  const own = read && !read.unavailable && read.tools.some(x => addonTool(x.name)?.addon === app.id)
  const on = read ? runTools(read, row) : []
  const grantMissing = asks.run && read && !read.unavailable && missingAddonGrant(on, read.tools, read.acts)
  const away = read ? read.tools.filter(x => x.standIn || (x.unavailable && on.includes(x.name))) : []
  const mayAct = asks.run && read && !read.unavailable && (read.acts.includes('act.addons') || read.acts.includes(`act.addons:${app.id}`))
  return (
    <div className="ao-agent" data-testid="delegation-agent-block" data-agent={row.agent}>
      <div className="ao-agent__head">
        <span className="ao-avatar" aria-hidden="true">{monogram(name)}</span>
        <div className="ao-agent__who">
          <h4 className="ao-agent__name">{name}{main && <Tag tone="accent" testId="delegation-role">{title(main)}</Tag>}{main && <Tag testId="default-chip" aria-describedby="ao-setup-default-agents">{t('setup.defaultChip')}</Tag>}</h4>
          <span className="ao-note">{(main && keyWords(main, 'description', i18n.language)) || (declared.length ? (main ? '' : t('setup.noRole')) : label)}</span>
        </div>
        <div className="ao-agent__acts">
          <Button size="sm" icon="wrench" disabled={busy || !read || read.unavailable} onClick={() => onTools(row.agent)} aria-label={t('setup.toolsNamed', { name })} data-testid="delegation-tools">{t('setup.tools')}</Button>
          <Button size="sm" variant="ghost" disabled={busy} aria-expanded={changing} onClick={() => setChanging(v => !v)} data-testid="delegation-change-agent">{t('setup.changeAgent')}</Button>
          <ActionMenu
            compact
            ariaLabel={t('card.menu', { name })}
            items={[
              { key: 'open', icon: 'external-link', label: t('setup.openAgent'), onClick: () => onNavigate(`/app/agents/${encodeURIComponent(row.agent)}/edit`) },
              ...free.map(r => ({ key: `give-${r.id}`, icon: 'plus', label: t('setup.giveRole', { role: title(r) }), onClick: () => setup.giveRole(r.id, row.agent), testId: `delegation-give-role-${r.id}` })),
              ...roles.map(r => ({ key: `take-${r.id}`, icon: 'minus', label: t('setup.takeRole', { role: title(r) }), onClick: () => setup.takeRole(row.key, r.id), testId: `delegation-take-role-${r.id}` })),
              { key: 'remove', icon: 'close', label: t('delegation.removeAgent'), onClick: () => setup.removeAgent(row.key), testId: 'delegation-remove-agent' },
            ]}
          />
        </div>
      </div>
      {changing && select}
      <div className="ao-agent__chips">
        {!read && <span className="ao-note" role="status">{t('setup.reading', { name })}</span>}
        {also.map(r => <Tag key={r.id} tone="accent">{t('setup.alsoRole', { role: title(r) })}</Tag>)}
        {own && <Tag tone="ok" icon="check">{t('setup.hasAddon')}</Tag>}
        {mayAct && <Tag tone="ok" icon="check">{t('setup.mayAct')}</Tag>}
        {grantMissing && <Tag tone="warn" icon="warning">{t('setup.mayNotAct')}</Tag>}
        {read && !read.unavailable && <Tag testId="delegation-tool-count">{t(row.toolMode === 'inherit' ? 'setup.toolCountFollows' : 'setup.toolCount', { ticked: on.length, count: read.tools.filter(x => !x.standIn).length })}</Tag>}
        {away.length > 0 && <Tag tone="warn" icon="clock" testId="delegation-tools-away">{t('setup.toolsAway', { count: away.length })}</Tag>}
      </div>
      {view.serverRunsAtOnce > 0 && (
        <p className="ao-agent__limit" data-testid="delegation-runs-limit" data-limited={limit > 0 || undefined}>
          <Icon name="clock" aria-hidden="true" />
          <span>
            {limit > 0
              ? <Trans t={t} i18nKey="setup.runsLimit.set" values={{ count: limit }} components={{ b: <b /> }} />
              : <Trans t={t} i18nKey="setup.runsLimit.none" values={{ count: view.serverRunsAtOnce }} components={{ b: <b /> }} />}
          </span>
          <Button variant="ghost" size="sm" to={`/app/agents/${encodeURIComponent(row.agent)}/edit#aed-sec-runs`} data-testid="delegation-runs-link">
            {t(limit > 0 ? 'setup.runsLimit.change' : 'setup.runsLimit.add')}
          </Button>
        </p>
      )}
      {view.inheritTools && row.toolMode === 'list' && read && !read.unavailable && (
        <FollowOffer app={app} title={app.title || app.id} read={read} row={row} busy={busy} onChange={(patch) => setup.setTools(row.key, patch)} />
      )}
      {was?.reconfirm && (
        <Callout tone="warn" testId="delegation-reconfirm">
          {t('delegation.reconfirm')}
          {toolsChanged.length > 0 && (
            <span className="ao-block" data-testid="delegation-tools-changed">
              {t('delegation.toolsChanged')}{' '}
              {toolsChanged.map((x, n) => <span key={x}>{n > 0 && ', '}<code>{x}</code></span>)}
            </span>
          )}
        </Callout>
      )}
      {read?.unavailable && (
        <Callout tone="warn" testId="delegation-agent-unavailable">
          {t(was ? 'delegation.agentUnavailable' : 'delegation.agentUnreadable')}
        </Callout>
      )}
    </div>
  )
}
