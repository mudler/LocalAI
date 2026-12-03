/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Link, useNavigate } from 'react-router-dom'
import { hostMemory, memoryFigure, fillStyle, percent } from './memory'
import Icon from '../Icon'
import ActionMenu from '../ActionMenu'
import Button from '../ui/Button'

function Bar({ pct, thin = false, label }) {
  return (
    <span
      className={`home-bar${thin ? ' home-bar--thin' : ''}`}
      role="img"
      aria-label={label}
      data-level={pct >= 90 ? 'warn' : undefined}
    >
      <span className="home-bar__fill" style={fillStyle(pct)} />
    </span>
  )
}

function Figure({ used, total }) {
  const f = memoryFigure(used, total)
  if (!f) return null
  return <span className="home-fig">{f.used} <span>/ {f.total} {f.unit}</span></span>
}

// One line about memory that opens into the list of loaded models. It opens by
// itself while a model is being staged and after a failure, because memory and
// models are the message then.
//
// The bar is the memory in use on the device, drawn as one solid fill. The API
// reports no per-model figure, so the list carries the model and its engine and
// no size.
//
// Every row leads somewhere: a node to its page, a model to its logs. Those
// are administrator pages, and no extra guard is needed for them: models is
// null for everyone else, so they get no strip at all.
//
// models is null while the server has not said which models are loaded: GET
// /system is for administrators, so for anyone else it stays unknown, and the
// strip is left out rather than claiming that nothing is loaded.
export default function HomeMemoryStrip({
  open, onOpenChange, models, resources, cluster, stagingOp, failedOp, onStop, onStopAll,
}) {
  const { t } = useTranslation('home')
  const navigate = useNavigate()
  if (!models) return null
  const count = models.length
  const host = hostMemory(resources)
  const clustered = !!cluster
  const body = clustered || count > 0 || host || stagingOp || failedOp

  let lead
  let text
  let mode = ''
  if (failedOp) {
    mode = 'error'
    lead = <Icon name="alert-circle" />
    text = <span><b>{failedOp.name || failedOp.id}</b> {t('strip.failed')}</span>
  } else if (stagingOp) {
    lead = <span className="home-spinner" aria-hidden="true" />
    text = (
      <span>
        <b>{t('strip.staging', { name: stagingOp.name || stagingOp.id })}</b>
        {stagingOp.nodeName ? ` ${t('strip.stagingTo', { node: stagingOp.nodeName })}` : ''}
      </span>
    )
  } else if (clustered) {
    lead = <span className="home-dot" aria-hidden="true" />
    text = (
      <span>
        <b data-testid="home-stat-loaded">{count}</b> {t('strip.modelsOn', { count })}{' '}
        <b data-testid="home-stat-nodes">{cluster.healthyCount}/{cluster.totalCount}</b> {t('strip.nodes', { count: cluster.totalCount })}
      </span>
    )
  } else {
    lead = <span className={`home-dot${count > 0 ? '' : ' home-dot--cold'}`} aria-hidden="true" />
    text = count > 0
      ? <span><b data-testid="home-stat-loaded">{count}</b> {t('strip.modelsLoaded', { count })}</span>
      : <span data-testid="home-stat-loaded-none">{t('strip.noneLoaded')}</span>
  }

  const memUsed = clustered ? cluster.usedMem : host?.used
  const memTotal = clustered ? cluster.totalMem : host?.total
  const memPct = clustered ? percent(cluster.usedMem, cluster.totalMem) : host?.pct
  const showMem = !failedOp && memTotal > 0

  return (
    <section className="home-strip" data-open={open ? 'true' : undefined} data-mode={mode || undefined} aria-label={t('strip.label')}>
      <button
        type="button"
        className="home-strip__head"
        aria-expanded={open}
        aria-controls="home-strip-body"
        onClick={() => onOpenChange(!open)}
        disabled={!body}
      >
        {lead}
        {text}
        {stagingOp && stagingOp.progress > 0 && !failedOp && (
          <>
            <Bar pct={stagingOp.progress} label={t('strip.progress', { name: stagingOp.name || stagingOp.id })} />
            <span className="home-fig">{Math.round(stagingOp.progress)}%</span>
          </>
        )}
        {showMem && !(stagingOp && stagingOp.progress > 0) && (
          <>
            {!clustered && <Bar pct={memPct} label={t('strip.memoryLabel')} />}
            <Figure used={memUsed} total={memTotal} />
          </>
        )}
        {!clustered && host && !failedOp && !stagingOp && (
          <span className="home-device">
            {host.isGpu ? (host.gpuCount > 1 ? t('strip.gpus', { count: host.gpuCount }) : (host.device || t('resourceGpu'))) : t('resourceRam')}
          </span>
        )}
        {clustered && !failedOp && !stagingOp && cluster.nodes.length > 0 && (
          <span className="home-mini">
            {cluster.nodes.slice(0, 3).map(n => (
              <span key={n.id} title={n.name}>
                <span className="home-mini__name">{n.name}</span>
                <Bar thin pct={percent(n.used, n.total)} label={`${n.name}: ${t('strip.memoryLabel')}`} />
              </span>
            ))}
          </span>
        )}
        <Icon name="chevron-down" className="home-strip__caret" />
      </button>

      {open && body && (
        <div className="home-strip__body" id="home-strip-body">
          {clustered && cluster.nodes.length > 0 && (
            <div className="home-section">
              <p className="home-section__title" aria-hidden="true">{t('strip.nodesLabel')}</p>
              <ul className="home-nodes" aria-label={t('strip.nodesLabel')}>
                {cluster.nodes.map(n => (
                  <li key={n.id}>
                    <Link className="home-nodes__row" to={`/app/nodes/${encodeURIComponent(n.id)}`} data-down={n.healthy ? undefined : 'true'}>
                      <span className={`home-dot${n.healthy ? '' : ' home-dot--cold'}`} aria-hidden="true" />
                      <span className="home-nodes__name" title={n.name}>{n.name}</span>
                      {n.total > 0
                        ? <Bar thin pct={percent(n.used, n.total)} label={`${n.name}: ${t('strip.memoryLabel')}`} />
                        : !n.healthy && <span className="home-nodes__state" aria-hidden="true">{t('strip.nodeDown')}</span>}
                      {!n.healthy && <span className="sr-only">{t('strip.nodeDown')}</span>}
                      <span className="home-nodes__fig"><Figure used={n.used} total={n.total} /></span>
                      <Icon name="chevron-right" className="home-nodes__go" />
                    </Link>
                  </li>
                ))}
              </ul>
              <Link className="home-strip__more" to="/app/nodes">
                {t('strip.allNodes')}
                <Icon name="arrow-right" />
              </Link>
            </div>
          )}

          {clustered && count > 0 && (
            <p className="home-section__title" aria-hidden="true">{t('loadedModels.heading')}</p>
          )}

          {count > 0 ? (
            <ul className="home-loaded" aria-label={t('loadedModels.heading')}>
              {[...models].sort((a, b) => a.id.localeCompare(b.id)).map(m => {
                const logs = `/app/backend-logs/${encodeURIComponent(m.id)}`
                const menuLabel = t('loadedModels.menu', { name: m.id })
                return (
                  <li key={m.id} className="home-loaded__row" data-testid="home-loaded-row">
                    <Link className="home-loaded__link" to={logs} title={m.id} aria-label={t('loadedModels.openLogs', { name: m.id })}>
                      <span className="home-dot" aria-hidden="true" />
                      <span className="home-loaded__name">
                        <code>{m.id}</code>
                        {/* The engine is shown when the model has a config to read it
                            from, and left out otherwise. */}
                        {m.backend && <small>{m.backend}</small>}
                      </span>
                    </Link>
                    <span className="home-loaded__menu">
                      <ActionMenu
                        ariaLabel={menuLabel}
                        align="end"
                        items={[
                          { key: 'edit', icon: 'pencil', label: t('loadedModels.edit'), onClick: () => navigate(`/app/model-editor/${encodeURIComponent(m.id)}`) },
                          { key: 'logs', icon: 'terminal', label: t('loadedModels.logs'), onClick: () => navigate(logs) },
                          { divider: true },
                          { key: 'stop', icon: 'stop', label: t('loadedModels.stop'), danger: true, onClick: () => onStop(m.id) },
                        ]}
                      />
                    </span>
                  </li>
                )
              })}
            </ul>
          ) : (
            <p className="home-loaded__empty">{t('statusLine.noModelsLoaded')}</p>
          )}

          {!clustered && host?.isGpu && host.ram && (
            <div className="home-ram">
              <span>{t('resourceRam')}</span>
              <Bar thin pct={percent(host.ram.used, host.ram.total)} label={t('strip.ramLabel')} />
              <Figure used={host.ram.used} total={host.ram.total} />
            </div>
          )}

          {count > 1 && (
            <div className="home-strip__foot">
              <Button size="sm" variant="ghost" onClick={onStopAll}>{t('loadedModels.stopAll')}</Button>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
