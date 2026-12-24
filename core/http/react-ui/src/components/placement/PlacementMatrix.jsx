/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { loadedOn, rulePlan, ruleTarget } from '../../utils/swarm'

const MATRIX_NODES = 8

// Where each rule's model is loaded now, would be planned, or could run,
// worked out in the browser from the rules and the node list. It is a preview
// and says so.
//
//   rules      the rules to draw a row for
//   nodes      the whole roster (workers that host models become columns)
//   rows       the loaded replicas, or null while they are unread
export default function PlacementMatrix({ rules, nodes, rows }) {
  const { t } = useTranslation('swarm')
  const backendNodes = nodes.filter(node => (node.node_type || 'backend') === 'backend')
  const columns = backendNodes.slice(0, MATRIX_NODES)
  if (rules.length === 0 || columns.length === 0) return null
  return (
    <section className="sw-section" aria-labelledby="sw-matrix-h" data-testid="placement-preview">
      <h2 className="sw-h2" id="sw-matrix-h">
        {t('matrix.title')} <span className="sw-badge-preview">{t('preview.label')}</span>
      </h2>
      <div className="dk-table-wrap sw-wrap">
        <table className="dk-table dk-table--compact sw-table sw-matrix">
          <caption className="dk-sr-only">{t('matrix.caption')}</caption>
          <thead>
            <tr>
              <th scope="col">{t('matrix.model')}</th>
              {columns.map(node => <th key={node.id} scope="col" className="dk-mono">{node.name}</th>)}
            </tr>
          </thead>
          <tbody>
            {rules.map(rule => {
              const plan = rulePlan(rule, nodes)
              const planned = new Map(plan.planned.map(p => [p.node.id, p.replicas]))
              const eligible = new Set(plan.eligible.map(n => n.id))
              const here = rows ? new Set(loadedOn(rows, nodes, ruleTarget(rule)).map(n => n.id)) : new Set()
              return (
                <tr key={rule.id || rule.model_name} data-row>
                  <th scope="row" className="dk-mono">{rule.model_name}</th>
                  {columns.map(node => {
                    const state = here.has(node.id) ? 'loaded' : planned.has(node.id) ? 'planned' : eligible.has(node.id) ? 'eligible' : 'no'
                    return <td key={node.id} data-cell={state}>{state === 'no' ? '—' : t(`matrix.cell.${state}`)}</td>
                  })}
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <p className="sw-note sw-note--quiet">
        {t('matrix.how')}
        {backendNodes.length > columns.length && ` ${t('matrix.more', { shown: columns.length, total: backendNodes.length })}`}
      </p>
    </section>
  )
}
