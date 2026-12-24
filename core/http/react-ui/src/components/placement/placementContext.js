import { createContext } from 'react'

// What the Placement page shares between its views and its header: one roster,
// one replica read, one rules read, and the rule sheet. See PlacementProvider.
export const PlacementContext = createContext(null)
