import { useCallback, useEffect, useMemo, useState } from 'react'
import { useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { modelsApi, nodesApi } from '../../utils/api'
import { useNodeList, useReplicas, useRules } from '../../hooks/useSwarm'
import { PlacementContext } from './placementContext'

// Owns what both views of the Placement page need: the node roster, the loaded
// replicas, the rules, and the rule sheet (which the header's "New rule", a
// rule row and the /app/scheduling?new=<model>&min=2 shortcut all open). The
// views read it through usePlacement().
export default function PlacementProvider({ children }) {
  const { t } = useTranslation('swarm')
  const addToast = useOutletContext()?.addToast
  const [params, setParams] = useSearchParams()
  const nodeList = useNodeList({ interval: 10000 })
  const replicas = useReplicas()
  const rules = useRules()
  const [sheet, setSheet] = useState(null)
  const [aliases, setAliases] = useState({})
  const sheetOpen = sheet !== null

  // Aliases only matter inside the sheet, so they are read when it first opens.
  const [aliasesAsked, setAliasesAsked] = useState(false)
  useEffect(() => {
    if (!sheetOpen || aliasesAsked) return undefined
    setAliasesAsked(true)
    let cancelled = false
    modelsApi.listAliases()
      .then(data => { if (!cancelled && Array.isArray(data)) setAliases(Object.fromEntries(data.map(a => [a.name, a.target]))) })
      .catch(() => {})
    return () => { cancelled = true }
  }, [sheetOpen, aliasesAsked])

  const openNewRule = useCallback((initial) => setSheet({ editing: false, initial }), [])
  const openRule = useCallback((rule) => setSheet({ editing: true, initial: rule }), [])
  const closeSheet = useCallback(() => setSheet(null), [])

  // The shortcut from Failover: /app/scheduling?new=<model>&min=2 opens the
  // sheet on a rule that asks for that many replicas. The address keeps working
  // as a deep link; the parameters are dropped once they are read.
  useEffect(() => {
    const model = params.get('new')
    if (!model) return
    setSheet({ editing: false, initial: { model_name: model, min_replicas: Number(params.get('min')) || 2, max_replicas: 0 } })
    setParams(current => { const next = new URLSearchParams(current); next.delete('new'); next.delete('min'); return next }, { replace: true })
  }, [params, setParams])

  const refreshRules = rules.refresh
  const loadReplicas = replicas.load
  const saveRule = useCallback(async config => {
    try {
      await nodesApi.setScheduling(config)
      addToast?.(t('rules.saved'), 'success')
      setSheet(null)
      refreshRules()
      loadReplicas(true)
    } catch (err) {
      addToast?.(t('rules.saveFailed', { message: err.message }), 'error')
    }
  }, [addToast, loadReplicas, refreshRules, t])

  const value = useMemo(() => ({
    nodes: nodeList.nodes,
    nodeStatus: nodeList.status,
    replicas,
    rules,
    aliases,
    sheet,
    openNewRule,
    openRule,
    closeSheet,
    saveRule,
    addToast,
  }), [nodeList.nodes, nodeList.status, replicas, rules, aliases, sheet, openNewRule, openRule, closeSheet, saveRule, addToast])

  return <PlacementContext.Provider value={value}>{children}</PlacementContext.Provider>
}
