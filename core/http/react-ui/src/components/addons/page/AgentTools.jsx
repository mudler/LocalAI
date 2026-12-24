/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../ui'
import { monogram } from '../addonState'
import { agentName } from '../../../addons/delegationModel'
import ToolPicker from './ToolPicker'

// The tool picker of one agent of Your setup.
export default function AgentTools({ app, title, setup, agent, onBack }) {
  const { t } = useTranslation('addons')
  const row = setup.draft.agents.find(r => r.agent === agent)
  const read = setup.choices[agent]
  const back = useRef(null)
  useEffect(() => { back.current?.querySelector('button')?.focus() }, [])
  // Seeing the tools is the review: a save may then settle what waited here.
  const shown = Boolean(row && read)
  const { markReviewed, view } = setup
  useEffect(() => { if (shown) markReviewed(agent) }, [shown, agent, view, markReviewed])
  const backButton = (
    <span ref={back}><Button size="sm" variant="ghost" icon="arrow-left" onClick={onBack} data-testid="tool-picker-back">{t('picker.back')}</Button></span>
  )
  if (!row || !read) {
    return (
      <div className="ao-picker" data-testid="delegation-agent-tools">
        {backButton}
        <p className="ao-note" role="status">{setup.status === 'ready' && !row ? t('picker.notChosen') : t('setup.loading')}</p>
      </div>
    )
  }
  const name = agentName(setup.view, agent)
  const others = setup.picks
    .filter(r => r.agent !== agent && setup.choices[r.agent] && !setup.choices[r.agent].unavailable && r.agentTools.length)
    .map(r => ({ id: r.agent, name: agentName(setup.view, r.agent), tools: setup.choices[r.agent].tools, ticked: r.agentTools }))
  return (
    <div className="ao-picker" data-testid="delegation-agent-tools">
      {backButton}
      <header className="ao-picker__head">
        <span className="ao-avatar" aria-hidden="true">{monogram(name)}</span>
        <div className="ao-picker__who">
          <h3 className="ao-box__title">{t('picker.title', { name })}</h3>
          <p className="ao-note">{t(row.toolMode === 'inherit' ? 'delegation.agentToolsNoteFollows' : 'delegation.agentToolsNote')}</p>
        </div>
      </header>
      <ToolPicker
        app={app} title={title} agent={agent} read={read} row={row} busy={setup.busy} others={others}
        offer={Boolean(setup.view.inheritTools)} listed={setup.stored(agent)?.agentTools || []}
        changed={new Set([...(setup.stale?.[agent] || []), ...(setup.stored(agent)?.toolsChanged || [])])}
        onChange={(patch) => setup.setTools(row.key, patch)}
      />
    </div>
  )
}
