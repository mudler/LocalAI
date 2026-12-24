import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { modelLogsPath } from '../../utils/entityLinks'
import { ruleTarget } from '../../utils/swarm'
import { useModelMenu } from '../entity/useModelMenu'

// The ActionMenu of a rule's row, in the list and in the preview. The model page
// and the editor are those of the name the rule carries; logs and stop act on
// the model it governs, which differs when the name is an alias.
export function useRuleMenu() {
  const { t } = useTranslation('common')
  const from = useTranslation('nav').t('items.scheduling')
  const navigate = useNavigate()
  const items = useModelMenu(from)
  return (rule, { loaded, onStop, after }) => ({
    compact: true,
    ariaLabel: t('entity.menu', { name: rule.model_name }),
    triggerLabel: t('entity.menuTrigger', { name: rule.model_name }),
    items: items({
      name: rule.model_name,
      onLogs: () => navigate(modelLogsPath(ruleTarget(rule))),
      stops: loaded
        ? [{ key: 'stop', icon: 'stop', label: t('entity.stopModel'), onClick: invoker => onStop(rule, invoker) }]
        : [],
      after,
    }),
  })
}
