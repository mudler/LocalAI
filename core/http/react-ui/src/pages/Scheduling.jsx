/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { loadedOn, ruleTarget } from '../utils/swarm'
import { useUnloadModel } from '../components/operate/useUnloadModel'
import { filterRules, kindCounts, ruleProblem } from '../utils/ruleFilter'
import HomeUndoToast from '../components/home/HomeUndoToast'
import PlacementMatrix from '../components/placement/PlacementMatrix'
import RuleRow from '../components/placement/RuleRow'
import RulesToolbar from '../components/placement/RulesToolbar'
import useUndoDelete, { UNDO_MS } from '../components/placement/useUndoDelete'
import { usePlacement } from '../components/placement/usePlacement'
import './swarm.css'
import '../components/placement/placement-rules.css'
import { Button, EmptyState, LoadError, Notice, SkeletonRows } from '../components/ui'

const NO_FILTERS = { query: '', kind: 'all', attention: false }

// Rules say which model may run where. Each is written as a sentence, shows
// where the model is loaded now, and opens in a side sheet to edit with a
// preview of what the draft would do. Deleting waits a few seconds so it can be
// taken back. This is the Rules view of the Placement page, which draws the
// title and the "New rule" action and owns the data and the sheet.
export default function Scheduling() {
  const { t } = useTranslation('swarm')
  const { nodes, nodeStatus, replicas, rules: rulesRead, openRule, addToast } = usePlacement()
  const { rules, loaded, status: rulesStatus, error: rulesError, refresh, retry } = rulesRead
  const [filters, setFilters] = useState(NO_FILTERS)
  const { pending, askDelete, undo, expire } = useUndoDelete({ addToast, refresh })

  const loadReplicas = replicas.load
  useEffect(() => { void loadReplicas() }, [loadReplicas])

  const ready = nodeStatus === 'ready'
  const live = useMemo(() => rules.filter(rule => rule.model_name !== pending?.model_name), [rules, pending])
  const visible = useMemo(() => filterRules(live, filters), [live, filters])
  const counts = useMemo(() => kindCounts(live), [live])
  const attentionCount = useMemo(() => live.filter(rule => ruleProblem(rule)).length, [live])
  const rows = replicas.state === 'loaded' ? replicas.rows : null
  const reloadReplicas = useCallback(() => loadReplicas(true), [loadReplicas])
  const unload = useUnloadModel({ addToast, onDone: reloadReplicas })
  const askStop = (rule, invoker) => {
    const name = ruleTarget(rule)
    unload.ask({ id: name, backend: rows?.find(row => row.model_name === name)?.backend_type, everywhere: true }, invoker)
  }

  return (
    <div className="sw-page" data-testid="placement-rules">
      <p className="sw-note">{t('rules.lede')}</p>

      {nodeStatus === 'error' && (
        <Notice severity="warn" title={t('placement.rosterFailed')} reason={t('placement.rosterFailedWhy')} testId="placement-roster-error" />
      )}
      {nodeStatus === 'single' && (
        <Notice severity="info" title={t('placement.single')} reason={t('placement.singleWhy')} testId="placement-single-install" />
      )}

      <section className="sw-section" aria-labelledby="sw-rules-h">
        <h2 className="sw-h2" id="sw-rules-h">{t('rules.heading')} {loaded && <span className="sw-count dk-mono">{live.length}</span>}</h2>
        {loaded && live.length > 1 && (
          <RulesToolbar filters={filters} onChange={setFilters} counts={counts} attentionCount={attentionCount} shown={visible.length} total={live.length} />
        )}
        {rulesStatus === 'loading' ? (
          <SkeletonRows count={3} label={t('placement.loading')} testId="rules-loading" />
        ) : rulesStatus === 'error' ? (
          <LoadError title={t('rules.loadFailed')} error={rulesError} onRetry={retry} testId="rules-error" />
        ) : loaded && live.length === 0 ? (
          <EmptyState
            variant="first-run"
            icon="pin"
            title={t('rules.emptyTitle')}
            level={3}
            body={t('rules.empty')}
            testId="rules-empty"
          />
        ) : visible.length === 0 ? (
          <EmptyState
            variant="no-results"
            icon="search"
            title={t('rules.filter.noneTitle')}
            level={3}
            body={t('rules.filter.none')}
            actions={<Button onClick={() => setFilters(NO_FILTERS)}>{t('rules.filter.clear')}</Button>}
            testId="rules-no-match"
          />
        ) : (
          <ol className="sw-rules">
            {visible.map(rule => (
              <RuleRow
                key={rule.id || rule.model_name}
                rule={rule}
                placed={rows ? loadedOn(rows, nodes, ruleTarget(rule)) : null}
                onOpen={openRule}
                onDelete={askDelete}
                onStop={askStop}
              />
            ))}
          </ol>
        )}
      </section>

      {ready && <PlacementMatrix rules={visible} nodes={nodes} rows={rows} onStop={askStop} />}

      {unload.dialog}

      {pending && (
        <HomeUndoToast
          message={t('rules.undoMessage', { name: pending.model_name })}
          undoLabel={t('rules.undo')}
          dismissLabel={t('rules.undoDismiss')}
          duration={UNDO_MS}
          testId="rule-undo-toast"
          onUndo={undo}
          onExpire={expire}
        />
      )}
    </div>
  )
}
