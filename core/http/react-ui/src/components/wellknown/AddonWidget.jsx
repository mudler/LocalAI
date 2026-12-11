/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Component, Suspense, useEffect, useLayoutEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Skeleton from '../Skeleton'
import Button from '../ui/Button'
import { useAddonRegistry } from '../../addons/useAddonRegistry'
import { homeWidgetState } from '../../addons/homeWidgets'
import { usable } from '../../addons/registryState'
import { addonDisplayName } from '../addons/addonState'
import { contentUnits, unitsKey } from '../../utils/homeGrid'

// The host's own message in place of a widget it cannot draw.
function Calm({ icon, title, text, role = 'status', testId, children }) {
  return (
    <div className="wk-addon__calm" role={role} data-testid={testId}>
      <p className="wk-ptile__calm-title"><Icon name={icon} /> {title}</p>
      {text && <p className="wk-ptile__calm-text">{text}</p>}
      {children}
    </div>
  )
}

function Failed({ onRetry }) {
  const { t } = useTranslation('workspace')
  return (
    <Calm icon="alert-circle" role="alert" testId="addon-widget-error" title={t('wellKnown.home.addon.failed')}>
      <Button size="sm" variant="secondary" icon="refresh" onClick={onRetry} data-testid="addon-widget-retry">{t('wellKnown.home.addon.retry')}</Button>
    </Calm>
  )
}

// The boundary of one widget: a throw of the add-on draws the failed state in
// its own tile. Try again mounts the component anew.
class WidgetBoundary extends Component {
  constructor(props) {
    super(props)
    this.state = { failed: false }
    this.retry = () => this.setState({ failed: false })
  }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  render() {
    return this.state.failed ? <Failed onRetry={this.retry} /> : this.props.children
  }
}

// AddonWidget is a widget of type addon: the host's frame around a component
// of an add-on's module. It holds the add-on's instance while it is on screen,
// so nothing is loaded for an add-on no widget of this person names.
//
//   w         the widget of home.json
//   size      the size on the Home grid, already one the widget offers
//   onUnits   gets the height of the content in row units, for the grid
//   onRemove  takes the widget out of home.json
export default function AddonWidget({ w, size, onUnits, onRemove }) {
  const { t } = useTranslation('workspace')
  const registry = useAddonRegistry()
  const { hold, revive, reload, refresh, allowed, language } = registry
  const view = homeWidgetState(w, registry)
  const { state, app, decl, instance, Component: Content, addonTitle } = view

  // Only a widget the add-on declares makes the host load its module.
  const wanted = allowed && decl && usable(app) ? app : null
  const key = wanted ? `${wanted.id}@${wanted.generation}` : ''
  useEffect(() => {
    if (!wanted) return undefined
    const handle = hold(wanted)
    return () => handle.release()
  }, [key]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (wanted && instance?.status === 'unavailable') revive(wanted)
  }, [key, instance?.status]) // eslint-disable-line react-hooks/exhaustive-deps

  const [box, setBox] = useState(null)
  useLayoutEffect(() => {
    if (!box) return undefined
    // Before the paint, and again whenever the content changes its height.
    const report = () => onUnits(unitsKey(w), contentUnits('addon', { px: box.offsetHeight }))
    report()
    const observer = new ResizeObserver(report)
    observer.observe(box)
    return () => observer.disconnect()
  }, [box, w.id, w.addon, w.widget, onUnits]) // eslint-disable-line react-hooks/exhaustive-deps

  const name = addonTitle || addonDisplayName(w.addon)
  const title = w.title || decl?.title || name
  const loading = <div role="status" aria-label={t('wellKnown.home.addon.loading')} data-testid="addon-widget-loading"><Skeleton variant="line" width="80%" /></div>

  let body
  if (state === 'loading') body = loading
  else if (state === 'error') body = <Failed onRetry={() => (app && usable(app) ? reload(app) : refresh())} />
  else if (state === 'ready') {
    body = (
      <WidgetBoundary key={instance.version}>
        {/* A component that suspends waits in its own tile, never the page. */}
        <Suspense fallback={loading}>
          <div className="wk-addon" data-addon={app.id} data-generation={instance.generation}>
            <Content size={size} />
          </div>
        </Suspense>
      </WidgetBoundary>
    )
  } else {
    body = (
      <Calm icon="puzzle" testId={`addon-widget-${state}`} title={t(`wellKnown.home.addon.${state}`, { name })}>
        <Button size="sm" variant="secondary" icon="trash" onClick={() => onRemove(w.id)} data-testid="addon-widget-remove">{t('wellKnown.home.addon.remove')}</Button>
      </Calm>
    )
  }

  return (
    <section className="wk-widget" data-testid={`home-widget-${w.id}`} data-state={state} data-size={size} aria-label={title} aria-busy={state === 'loading' || undefined}>
      <h2><span>{title}</span>{name && name !== title && <span className="wk-widget__aside">{name}</span>}</h2>
      <div className="wk-widget__body">
        <div className="wk-addon__measure" ref={setBox}>{body}</div>
      </div>
    </section>
  )
}
