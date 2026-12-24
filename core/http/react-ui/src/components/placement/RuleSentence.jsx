/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Fragment } from 'react'
import { ruleKind, selectorOf } from '../../utils/swarm'
import ModelRef from '../entity/ModelRef'

// "{{model}} keeps ..." with the model and the labels drawn as real elements.
function fill(template, parts) {
  return template.split(/(\{\{\w+\}\})/).map((piece, index) => {
    const match = piece.match(/^\{\{(\w+)\}\}$/)
    return match ? <Fragment key={index}>{parts[match[1]]}</Fragment> : piece
  })
}

// A rule as one readable sentence, with its routing policy as a second one.
// `from` names the page, for Back from the model's page. Without it the model's
// name is not a link: the sentence is on that model's own page.
export default function RuleSentence({ rule, t, from }) {
  const kind = ruleKind(rule)
  const pairs = Object.entries(selectorOf(rule))
  const model = from
    ? <ModelRef name={rule.model_name} from={from} className="dk-mono entity-ref--strong" />
    : <strong className="dk-mono">{rule.model_name}</strong>
  const labels = pairs.length > 0
    ? <span className="sw-sels">{pairs.map(([k, v]) => <code key={k} className="sw-sel dk-mono">{k}={v}</code>)}</span>
    : null
  const min = Number(rule.min_replicas) || 0
  const max = Number(rule.max_replicas) || 0
  const policy = rule.route_policy === 'prefix_cache' ? t('rules.byPrefix') : rule.route_policy === 'round_robin' ? t('rules.byRound') : ''
  let key
  if (kind === 'spread') key = labels ? 'rules.sentence.spreadLabels' : 'rules.sentence.spreadAll'
  else if (kind === 'autoscale') {
    const range = max === 0 ? 'atLeast' : min === max ? 'exactly' : min === 0 ? 'upTo' : 'between'
    key = `rules.sentence.auto.${range}${labels ? 'Labels' : 'Any'}`
  } else if (kind === 'placement') key = 'rules.sentence.placement'
  else key = 'rules.sentence.inactive'
  return <>{fill(t(key, { min, max }), { model, labels })}{policy && <>{' '}{policy}</>}</>
}
