// The draft of a placement rule, as the rule sheet edits it. The sheet used to
// keep nine pieces of state and build the same config object in two places (the
// preview and the save); here the draft is one object, a reducer changes it,
// and one function turns it into the config the API takes.
//
//   draftFromRule(rule)   a draft for a saved rule, or a starting one
//   draftReducer          { type: 'set', field, value } | { type: 'selector/add' |
//                         'selector/remove' ... }
//   draftToConfig(draft)  the body of POST /api/nodes/scheduling
//   isDraftValid(draft)   whether the rule can be saved

import { selectorOf } from './swarm.js'

export const MODES = ['placement', 'autoscaling', 'spread']

// Which of the three ways of writing a rule a saved one is.
export function modeOf(rule) {
  if (!rule) return 'placement'
  if (rule.spread_all) return 'spread'
  if (rule.min_replicas > 0 || rule.max_replicas > 0) return 'autoscaling'
  return 'placement'
}

// An empty routing policy means "inherit the cluster default", and a threshold
// of 0 inherits too, so they stay out of effect until set.
export function draftFromRule(rule) {
  return {
    mode: modeOf(rule),
    modelName: rule?.model_name || '',
    selector: selectorOf({ node_selector: rule?.node_selector }),
    minReplicas: rule?.min_replicas ?? 1,
    maxReplicas: rule?.max_replicas ?? 0,
    routePolicy: rule?.route_policy || '',
    balanceAbs: rule?.balance_abs_threshold ?? 0,
    balanceRel: rule?.balance_rel_threshold ?? 0,
    minPrefix: rule?.min_prefix_match ?? 0,
  }
}

export function draftReducer(draft, action) {
  switch (action.type) {
    case 'set':
      return { ...draft, [action.field]: action.value }
    case 'selector/add':
      return { ...draft, selector: { ...draft.selector, [action.key]: action.value } }
    case 'selector/remove': {
      const selector = { ...draft.selector }
      delete selector[action.key]
      return { ...draft, selector }
    }
    default:
      return draft
  }
}

export function isDraftValid(draft) {
  if (!draft.modelName) return false
  if (draft.mode === 'placement') return Object.keys(draft.selector).length > 0
  if (draft.mode === 'spread') return true
  return draft.minReplicas > 0 || draft.maxReplicas > 0
}

// The rule as the API stores it. Fields of another mode are zeroed so a rule
// switched from auto-scaling to spread does not keep its replica counts.
export function draftToConfig(draft) {
  const hasSelector = Object.keys(draft.selector).length > 0
  return {
    model_name: draft.modelName,
    node_selector: hasSelector ? draft.selector : undefined,
    min_replicas: draft.mode === 'autoscaling' ? draft.minReplicas : 0,
    max_replicas: draft.mode === 'autoscaling' ? draft.maxReplicas : 0,
    spread_all: draft.mode === 'spread',
    route_policy: draft.routePolicy,
    balance_abs_threshold: draft.balanceAbs,
    balance_rel_threshold: draft.balanceRel,
    min_prefix_match: draft.minPrefix,
  }
}
