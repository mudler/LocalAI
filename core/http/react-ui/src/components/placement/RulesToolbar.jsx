/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { KIND_FILTERS } from '../../utils/ruleFilter'
import { SearchField, Segmented, Switch } from '../ui'

// The Rules view's toolbar: a search on the model name, a filter by kind and a
// switch that keeps only the rules that need attention (shadowed, cannot be
// met, or an alias that points at nothing). The counts are of all the rules, so
// a person sees what a filter would leave before pressing it.
export default function RulesToolbar({ filters, onChange, counts, attentionCount, shown, total }) {
  const { t } = useTranslation('swarm')
  const options = [
    { id: 'all', label: t('rules.filter.all'), count: counts.all },
    ...KIND_FILTERS
      .filter(kind => counts[kind] > 0 || filters.kind === kind)
      .map(kind => ({ id: kind, label: t(`rules.kind.${kind}`), count: counts[kind] })),
  ]
  return (
    <div className="pl-toolbar" role="search" data-testid="rules-toolbar">
      <SearchField
        className="pl-toolbar__search"
        value={filters.query}
        onChange={query => onChange({ ...filters, query })}
        label={t('rules.filter.search')}
        testId="rules-search"
      />
      <Segmented
        label={t('rules.filter.kind')}
        options={options}
        value={filters.kind}
        onChange={kind => onChange({ ...filters, kind })}
        itemTestId="rules-kind-"
      />
      <label className="pl-toolbar__attention">
        <Switch
          checked={filters.attention}
          onChange={attention => onChange({ ...filters, attention })}
          label={t('rules.filter.attention', { n: attentionCount })}
          testId="rules-attention"
        />
        <span aria-hidden="true">{t('rules.filter.attention', { n: attentionCount })}</span>
      </label>
      <span className="pl-toolbar__count dk-mono" role="status" data-testid="rules-showing">{t('rules.filter.showing', { shown, total })}</span>
    </div>
  )
}
