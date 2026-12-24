import { useContext } from 'react'
import { PlacementContext } from './placementContext'

// The shared state of the Placement page. Rules and Failover both read it, so
// switching views does not fetch the roster, the replicas or the rules again.
export function usePlacement() {
  const value = useContext(PlacementContext)
  if (!value) throw new Error('usePlacement needs a PlacementProvider above it')
  return value
}
