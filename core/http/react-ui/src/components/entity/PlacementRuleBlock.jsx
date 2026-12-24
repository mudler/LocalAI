/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useRules } from '../../hooks/useSwarm'
import { rulePath } from '../../utils/entityLinks'
import { ruleKind, ruleTarget } from '../../utils/swarm'
import RuleSentence from '../placement/RuleSentence'
import { Button, Tag } from '../ui'
import '../../pages/swarm.css'
import './entity.css'

// The placement rule that governs a model: its sentence and the way to it on
// the Placement page. A rule under an alias governs the model it points at, so
// it counts when the model has none of its own.
export default function PlacementRuleBlock({ modelName }) {
  const { t } = useTranslation('swarm')
  const tm = useTranslation('models').t
  const { rules, status } = useRules()
  const rule = rules.find(r => r.model_name === modelName) || rules.find(r => ruleTarget(r) === modelName)

  let body
  if (status === 'loading') body = <span className="dk-skeleton dk-skeleton--line" role="status" aria-label={tm('page.rule.loading')} />
  // Unread is not the same as absent: offering "Add rule" then would replace one.
  else if (status === 'error') body = <p className="dk-hint" role="alert">{t('rules.loadFailed')}</p>
  else {
    body = (
      <div className="entity-rule">
        <div className="entity-rule__main">
          <p>{rule ? <RuleSentence rule={rule} t={t} /> : tm('page.rule.none')}</p>
          <p className="entity-rule__meta">
            {rule && <Tag tone="accent">{t(`rules.kind.${ruleKind(rule)}`)}</Tag>}
            <Link className="entity-ref" to="/app/scheduling">{tm('page.rule.all')}</Link>
          </p>
        </div>
        <Button size="sm" icon={rule ? 'edit' : 'plus'} to={rulePath(rule ? rule.model_name : modelName)}>
          {rule ? t('rules.edit') : tm('page.rule.add')}
        </Button>
      </div>
    )
  }

  return (
    <section className="entity-rule-section" aria-labelledby="entity-rule-h" data-testid="model-rule">
      <h2 className="entity-h" id="entity-rule-h">{tm('page.rule.title')}</h2>
      {body}
    </section>
  )
}
