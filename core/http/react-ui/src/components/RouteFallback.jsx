import { readSidebarCollapsed } from '../utils/sidebarState'
import PageLoading from './PageLoading'

// Keep the real sidebar and header in place while the route module loads.
export default function RouteFallback() {
  return <div className="route-fallback page"><PageLoading /></div>
}

// Reserve the same column as the real sidebar without drawing a second set
// of placeholder rows. The catalog embeds this within a preview.
export function ShellFallback({ embedded = false }) {
  const collapsed = readSidebarCollapsed()
  return (
    <div
      className={`app-shell-fallback${collapsed ? ' is-collapsed' : ''}${embedded ? ' is-embedded' : ''}`}
      data-testid="shell-fallback"
    >
      <div className="app-shell-fallback__side" aria-hidden="true" />
      <div className="app-shell-fallback__top" aria-hidden="true" />
      <div className="app-shell-fallback__main page">
        <PageLoading connecting={!embedded} />
      </div>
    </div>
  )
}
