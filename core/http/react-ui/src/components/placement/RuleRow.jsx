/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'
import { ruleKind, ruleTarget } from '../../utils/swarm'
import { ruleProblem } from '../../utils/ruleFilter'
import { Button, Tag } from '../ui'
import ActionMenu from '../ActionMenu'
import ModelRef from '../entity/ModelRef'
import WorkerRef from '../entity/WorkerRef'
import { useRuleMenu } from './useRuleMenu'
import RuleSentence from './RuleSentence'

// One rule of the list: its sentence, the facts under it, Edit, and a menu of
// what can be done with the model and the rule.
// The whole row opens the rule in the sheet for a pointer; Edit is the same
// action for the keyboard and for a screen reader, so the row itself is not a
// control and the buttons do not open the sheet twice.
//
//   placed   the nodes that hold the model now, or null while that is unread
//   onStop   asks to stop the model the rule governs
export default function RuleRow({ rule, placed, onOpen, onDelete, onStop }) {
  const { t, i18n } = useTranslation('swarm')
  const from = useTranslation('nav').t('items.scheduling')
  const menu = useRuleMenu()
  const kind = ruleKind(rule)
  const problem = ruleProblem(rule)
  const governs = rule.target_model && rule.target_model !== rule.model_name ? rule.target_model : null
  const dangling = rule.model_is_alias && !governs
  const until = rule.unsatisfiable_until ? new Date(rule.unsatisfiable_until) : null
  const unsatisfiable = until && until.getTime() > Date.now()
  const stop = event => event.stopPropagation()
  // Selecting text in a row to copy it is not a request to open the rule.
  // A click on a name follows the name and leaves the sheet shut.
  const open = event => {
    if (event.target.closest('a')) return
    if (!window.getSelection?.()?.toString()) onOpen(rule)
  }

  return (
    <li
      className="sw-rule"
      data-kind={kind}
      data-attention={problem || undefined}
      data-testid="rule-row"
      onClick={open}
    >
      <div className="sw-rule__main">
        <p className="sw-rule__sentence"><RuleSentence rule={rule} t={t} from={from} /></p>
        <p className="sw-rule__meta">
          <Tag tone="accent">{t(`rules.kind.${kind}`)}</Tag>
          <span>{rule.route_policy ? t(`rules.route.${rule.route_policy}`, rule.route_policy) : t('rules.route.default')}</span>
          {placed && (placed.length > 0
            ? (
              <span>{t('rules.placedOn')}{' '}
                <strong className="dk-mono">
                  {placed.map((node, index) => <Fragment key={node.id}>{index > 0 && ', '}<WorkerRef id={node.id} name={node.name} /></Fragment>)}
                </strong>
              </span>
            )
            : <span>{t('rules.notLoaded')}</span>)}
          {governs && <Tag icon="arrow-right" mono className="scheduling-rule-target"><ModelRef name={governs} from={from} /></Tag>}
          {dangling && <Tag tone="error" icon="alert-circle" className="scheduling-rule-target--broken">{t('rules.aliasBroken')}</Tag>}
          {rule.route_policy === 'prefix_cache' && !!(rule.min_prefix_match || rule.balance_abs_threshold || rule.balance_rel_threshold) && (
            <span className="dk-mono">{t('rules.thresholds', {
              match: rule.min_prefix_match || t('rules.inherit'),
              abs: rule.balance_abs_threshold || t('rules.inherit'),
              rel: rule.balance_rel_threshold || t('rules.inherit'),
            })}</span>
          )}
          {rule.shadowed && (
            <Tag tone="warn" icon="eye-off" title={t('rules.shadowedTitle')} className="scheduling-rule-shadowed">{t('rules.shadowed')}</Tag>
          )}
          {!rule.shadowed && unsatisfiable && (
            <Tag tone="warn" icon="warning" title={t('rules.unsatisfiableTitle', { when: until.toLocaleString(i18n.language) })} className="sw-unsat">
              {t('rules.unsatisfiable', { time: until.toLocaleTimeString(i18n.language, { hour: '2-digit', minute: '2-digit' }) })}
            </Tag>
          )}
        </p>
      </div>
      <div className="sw-rule__acts scheduling-rule-actions" onClick={stop}>
        <Button variant="ghost" icon="edit" aria-label={t('rules.editNamed', { name: rule.model_name })} title={t('rules.edit')} onClick={() => onOpen(rule)} />
        <ActionMenu {...menu(rule, {
          loaded: !!placed?.length,
          onStop,
          after: [{ key: 'delete-rule', icon: 'trash', label: t('rules.delete'), danger: true, onClick: () => onDelete(rule) }],
        })} />
      </div>
    </li>
  )
}
