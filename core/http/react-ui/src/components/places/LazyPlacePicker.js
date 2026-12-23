import { lazy } from 'react'

// The place picker is the host's own, loaded when someone opens it.
export default lazy(() => import('./PlacePicker'))
