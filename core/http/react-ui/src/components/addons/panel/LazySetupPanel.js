import { lazy } from 'react'

// The setup panel is the host's own, loaded when someone opens it.
export default lazy(() => import('./SetupPanel'))
