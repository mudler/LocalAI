/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useAuth } from '../../context/AuthContext'
import { useDistributedMode } from '../../hooks/useDistributedMode'
import PlacementRuleBlock from './PlacementRuleBlock'
import WhereItRuns from './WhereItRuns'

// What a cluster knows about one model: the workers that hold it and the rule
// that places it. A single install has neither, and the cluster routes are for
// admins, so anyone else and any single install get nothing.
//
//   replicas   also list the workers, for a view with room for the table
export default function ModelPlacement({ modelName, replicas = false, addToast }) {
  const { isAdmin } = useAuth()
  const { enabled } = useDistributedMode({ enabled: isAdmin })
  if (!isAdmin || !enabled) return null
  return (
    <>
      {replicas && <WhereItRuns modelName={modelName} addToast={addToast} />}
      <PlacementRuleBlock modelName={modelName} />
    </>
  )
}
