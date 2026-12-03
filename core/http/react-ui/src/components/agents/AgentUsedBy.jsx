/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { chatAgentsApi } from '../../utils/api'
import Icon from '../Icon'
import { automationHref } from './agentAutomations'

// "Used by automations": the workflows with a step of this agent. The
// one-step automations that ask it are its triggers, listed above. A list
// that fails to load shows nothing: "none" would not be true.
export default function AgentUsedBy({ agentId }) {
  const { t } = useTranslation('agents')
  const [list, setList] = useState(null)
  useEffect(() => {
    let live = true
    chatAgentsApi.automations(agentId).then((r) => { if (live) setList((r.automations || []).filter((a) => a.kind === 'workflow')) }).catch(() => {})
    return () => { live = false }
  }, [agentId])
  if (list === null) return null
  return (
    <section className="ag-group" aria-labelledby="ag-used-by-h" data-testid="agent-used-by">
      <div className="ag-section-head">
        <h2 className="ag-h2" id="ag-used-by-h">{t('usedBy.title')}</h2>
      </div>
      {list.length === 0 ? <p className="ag-note">{t('usedBy.none')}</p> : (
        <div className="ag-runs">
          {list.map((a) => (
            <Link key={a.id} className="ag-run-row" to={automationHref(a)} data-testid="agent-used-by-item">
              <span className="ag-run-row__main">
                <span className="ag-run-row__title">{a.name}</span>
                <span className="ag-run-row__line">{t('usedBy.step')}</span>
              </span>
              <Icon name="chevron-right" />
            </Link>
          ))}
        </div>
      )}
    </section>
  )
}
