import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { modelsApi, nodesApi } from '../../utils/api'
import { useNodeList, useReplicas, useRules } from '../../hooks/useSwarm'
import { PlacementContext } from './placementContext'

// Owns what both views of the Placement page need: the node roster, the loaded
// replicas, the rules, and the rule sheet (which the header's "New rule", a
// rule row and the addresses /app/scheduling?new=<model>&min=2 and
// ?rule=<model> all open). The views read it through usePlacement().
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
  // A ref, not state: a state change here would run the effect again and its
  // cleanup would drop the answer that is on its way.
  const aliasesAsked = useRef(false)
  useEffect(() => {
    if (!sheetOpen || aliasesAsked.current) return
    aliasesAsked.current = true
    modelsApi.listAliases()
      .then(data => { if (Array.isArray(data)) setAliases(Object.fromEntries(data.map(a => [a.name, a.target]))) })
      .catch(() => {})
  }, [sheetOpen])

  const openNewRule = useCallback((initial) => setSheet({ editing: false, initial }), [])
  const openRule = useCallback((rule) => setSheet({ editing: true, initial: rule }), [])
  // ?rule=<model> is the address of one rule: its sheet, or a new rule for a
  // model that has none. It stays in the address while the sheet is open, so a
  // reload opens it again. It waits for the rules to be read: to take a model
  // for unruled would let a save replace the rule it has.
  const linked = params.get('rule')
  const opened = useRef(null)
  useEffect(() => {
    if (!linked) { opened.current = null; return }
    if (!rules.loaded || opened.current === linked) return
    opened.current = linked
    const found = rules.rules.find(rule => rule.model_name === linked)
    setSheet(found ? { editing: true, initial: found } : { editing: false, initial: { model_name: linked } })
  }, [linked, rules.loaded, rules.rules])
  const dropLink = useCallback(() => {
    if (!linked) return
    setParams(current => { const next = new URLSearchParams(current); next.delete('rule'); return next }, { replace: true })
  }, [linked, setParams])
  const closeSheet = useCallback(() => { setSheet(null); dropLink() }, [dropLink])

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
      closeSheet()
      refreshRules()
      loadReplicas(true)
    } catch (err) {
      addToast?.(t('rules.saveFailed', { message: err.message }), 'error')
    }
  }, [addToast, closeSheet, loadReplicas, refreshRules, t])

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
