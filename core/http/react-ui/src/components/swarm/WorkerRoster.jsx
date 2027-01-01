/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { groupNodes, nodeLifecycleAction } from '../../utils/nodeFleet'
import { combinedMemoriesOf, isDown, memoryOf } from '../../utils/swarm'
import { isSplit } from '../../utils/workerRoster'
import { evictionException, hardwareOf, statusOf } from '../../utils/workerStatus'
import { NO_VALUE, formatRate, readTelemetry, tempLevel } from '../../utils/nodeTelemetry'
import { ageText, isDim, niceMax, peakOf, readingOf, stateText, summarizeHistory } from '../../utils/readings'
import { splitPath, workerPath } from '../../utils/entityLinks'
import { splitStatusOf } from './splitStatus'
import { cssVars } from '../../utils/modelLedger'
import { formatBytes } from '../nodes/nodeStatus'
import { Button, Tag } from '../ui'
import Figure from './Figure'
import { MiniBars } from './MachineCharts'

const GB = 1024 ** 3
const gb = bytes => {
  const value = bytes / GB
  return value >= 10 || value === 0 ? String(Math.round(value)) : String(Math.round(value * 10) / 10)
}

// The roster: every machine of the cluster in one list, whatever way it
// connects. A row is a link to the page of the worker: who it is, its state,
// its models, what it generates, its GPU, its memory and its GPU power. A
// model-split worker is a row too, marked as such. The checkbox is for bulk
// actions on nodes. The page owns selection and sorting.
//
//   batch   the downsampled hour of every worker (useFleetHistory): undefined
//           while it is not read, null when the server has none
//   cluster the cluster unload setting, or null: a worker that differs is tagged
//   local   this machine of a worker pool, or null: the first row, with the
//           same columns. It is not a node, so it cannot be selected.
export default function WorkerRoster({
  rows, reasons, selectedIds, onSelectionChange, groupBy, onApprove, busyId, modelsByNode, batch, cluster, now, local = null,
}) {
  const { t } = useTranslation('swarm')
  const { t: tc } = useTranslation('cluster')
  const nodeRows = rows.filter(row => !isSplit(row))
  const splitRows = rows.filter(isSplit)
  const groups = groupNodes(nodeRows, groupBy)
  if (splitRows.length > 0) {
    // With no grouping the model-split workers follow the nodes in the one list;
    // with a grouping they are a group of their own.
    if (groupBy === 'none' || !groupBy) groups[0].nodes = [...groups[0].nodes, ...splitRows]
    else groups.push({ key: 'model-split', label: tc('roster.splitGroup'), nodes: splitRows })
  }
  const selectable = nodeRows.map(node => node.id)
  const selectedVisible = selectable.filter(id => selectedIds.has(id)).length
  const setMany = (ids, selected) => {
    const next = new Set(selectedIds)
    ids.forEach(id => (selected ? next.add(id) : next.delete(id)))
    onSelectionChange(next)
  }
  // One scale for every row, so the bars of two machines can be compared.
  const scale = niceMax(peakOf(batch ? [...batch.byNode.values()] : [], 'tps'))
  const age = ts => ageText(ts, tc, now)

  const status = ({ tone, word, reason, title }, extra) => (
    <span className="wk-status" data-tone={tone} title={title || undefined} data-testid="row-status">
      <span className="wk-status__word">{word}</span>
      {extra || <span className="wk-status__reason">{reason || ' '}</span>}
    </span>
  )

  const nodeRow = node => {
    const down = isDown(node)
    const agent = node.node_type === 'agent'
    const telemetry = readTelemetry(node, { down, now })
    const history = batch?.byNode.get(node.id)
    // A worker that the answer leaves out has no point: it was read, and is empty.
    const summary = batch === undefined ? undefined : summarizeHistory(history || null)
    const lastSeen = Date.parse(node.last_heartbeat)
    const of = (key, live) => readingOf({ key, live, summary, down, lastSeen, now })
    const tps = telemetry.live
      ? { value: telemetry.live.output, state: telemetry.live.output === null ? 'unreported' : 'live' }
      : of('tps', telemetry.tps)
    const gpu = of('gpu', telemetry.gpuPercent)
    const watts = of('watts', telemetry.watts)
    const memory = memoryOf(node)
    const percent = memory ? Math.round(memory.usagePercent) : null
    const combined = combinedMemoriesOf(node)
    const splitLabel = combined.length > 0
      ? t('table.withSplitWorkers', {
        value: combined.map(c => `${formatBytes(c.total)} (${t(`split.engine.${c.engine === 'mlx' ? 'mlx' : 'llama'}`)})`).join(' · '),
      })
      : ''
    const memorySub = [splitLabel, down && node.last_heartbeat ? age(Date.parse(node.last_heartbeat)) : ''].filter(Boolean).join(' · ')
    const models = modelsByNode ? modelsByNode.get(node.id) || [] : null
    const tag = evictionException(node, cluster)
    const figure = (reading, format, unit) => (reading.value === null
      ? { value: reading.state === 'loading' ? ' ' : NO_VALUE }
      : { value: format(reading.value), unit })
    const second = reading => (reading.state === 'unreported' || reading.value === null ? '' : stateText(reading, tc, { now }))
    // A GPU that answers now says its temperature; an old value says its age.
    const gpuSub = gpu.state === 'live' && telemetry.tempC !== null ? `${Math.round(telemetry.tempC)} °C` : second(gpu)

    return (
      <div key={node.id} className="wk-row" role="row" data-row data-local={node.local || undefined} data-testid={node.local ? 'this-machine-row' : undefined} data-entity={node.name} data-selected={selectedIds.has(node.id) ? 'true' : undefined} data-down={down ? '' : undefined}>
        <span className="wk-c-check" role="cell">
          {!node.local && <input className="dk-check" type="checkbox" aria-label={t('table.select', { name: node.name })} checked={selectedIds.has(node.id)} onChange={event => setMany([node.id], event.target.checked)} />}
        </span>
        <span className="wk-c-name" role="cell">
          <span className="wk-name">
            <Link className="wk-row__main dk-mono" to={node.local ? '/app/nodes?view=machine' : workerPath(node.id)}>{node.name}</Link>
            {tag && !node.local && <Tag icon={tag === 'keeps' ? 'lock' : 'swap'} title={t(`eviction.value.${tag === 'keeps' ? 'neverNode' : 'allowedNode'}`)} testId="row-eviction">{tc(`tag.${tag}`)}</Tag>}
          </span>
          <span className="wk-sub">{hardwareOf(node, t)}</span>
        </span>
        <span className="wk-c-status" role="cell">
          {status(statusOf(node, reasons.get(node.id), t, { ageText: age, now }), nodeLifecycleAction(node.status) === 'approve'
            ? <Button size="sm" className="wk-approve" aria-label={t('table.approve', { name: node.name })} disabled={busyId === node.id} onClick={() => onApprove(node.id)}>{t('actions.approve')}</Button>
            : node.local
              ? <span className="wk-status__reason" title={t('localMachine.host')} data-testid="this-machine-chip">{t('localMachine.chip')}</span>
              : null)}
        </span>
        <span className="wk-c-models" role="cell" data-testid="row-models">
          <Models agent={agent} models={models} count={node.model_count} t={t} />
        </span>
        <span className="wk-c-tps" role="cell" data-testid="row-tps">
          <Figure
            label={tc(telemetry.live ? 'live.total' : 'telemetry.throughput')}
            {...(agent ? { value: NO_VALUE } : figure(tps, formatRate, 'tok/s'))}
            sub={agent ? '' : telemetry.live ? tc(tps.value === null ? 'live.unavailable' : 'live.window')
              : stateText(tps, tc, { now, live: tc('live.completed') })}
            dim={!agent && isDim(tps)} state={agent ? 'unreported' : tps.state}
          />
          <MiniBars history={agent ? null : history} max={scale} now={now} label={tc('telemetry.lastHourTpsOf', { name: node.name })} />
        </span>
        <span className="wk-c-gpu" role="cell" data-testid="row-gpu">
          <Figure label="GPU" {...figure(gpu, v => String(Math.round(v)), '%')} sub={gpuSub} dim={isDim(gpu)} level={gpu.state === 'live' ? tempLevel(telemetry.tempC) : null} state={gpu.state} />
        </span>
        <span className="wk-c-mem" data-combined={splitLabel ? true : undefined} role="cell" data-testid="row-memory">
          <Memory label={t('table.memoryShort')} memory={memory} percent={percent} dim={down} sub={memorySub} t={t} />
        </span>
        <span className="wk-c-power" role="cell" data-testid="row-power">
          <Figure label={tc('telemetry.power')} {...figure(watts, v => String(Math.round(v)), 'W')} sub={second(watts)} dim={isDim(watts)} state={watts.state} />
        </span>
      </div>
    )
  }

  const splitRow = row => {
    const worker = row._split
    const offline = row._splitState.key === 'offline'
    const engine = t(`split.engine.${worker.engine === 'mlx' ? 'mlx' : 'llama'}`)
    return (
      <div key={row.id} className="wk-row" role="row" data-row data-split data-entity={row.name} data-testid={`split-worker-${worker.id}`} data-down={offline ? '' : undefined}>
        <span className="wk-c-check" role="cell" />
        <span className="wk-c-name" role="cell">
          <span className="wk-name">
            <Link className="wk-row__main dk-mono" to={splitPath(worker.id)}>{row.name}</Link>
            <Tag tone="accent" testId="split-mark">{tc('tag.split')}</Tag>
          </span>
          <span className="wk-sub">{[engine, worker.memory_bytes > 0 ? formatBytes(worker.memory_bytes) : null].filter(Boolean).join(' · ')}</span>
        </span>
        <span className="wk-c-status" role="cell">{status(splitStatusOf(worker, tc))}</span>
        <span className="wk-c-models" role="cell" data-testid="row-models">
          <span>{tc('roster.lendsTo')}</span>
          <span className="wk-sub">{row.attached_to || t('split.thisServer')}</span>
        </span>
        <span className="wk-c-tps" role="cell" data-testid="row-tps"><Figure label={tc('telemetry.throughput')} value={NO_VALUE} /><MiniBars max={scale} now={now} label={tc('telemetry.lastHourTpsOf', { name: row.name })} /></span>
        <span className="wk-c-gpu" role="cell" data-testid="row-gpu"><Figure label="GPU" value={NO_VALUE} /></span>
        <span className="wk-c-mem" role="cell" data-testid="row-memory">
          <Figure label={t('table.memoryShort')} value={worker.memory_bytes > 0 ? formatBytes(worker.memory_bytes) : NO_VALUE} dim={offline} />
          <span className="dk-meter wk-meter" aria-hidden="true" />
        </span>
        <span className="wk-c-power" role="cell" data-testid="row-power"><Figure label={tc('telemetry.power')} value={NO_VALUE} /></span>
      </div>
    )
  }

  const head = (key, label) => <span className={`wk-c-${key}`} role="columnheader">{label}</span>

  return (
    <div className="wk-list" data-testid="nodes-table" role="table" aria-label={t('table.caption')}>
      <div className="wk-list__head" role="row">
        <span className="wk-c-check" role="columnheader">
          <label>
            <input
              className="dk-check" type="checkbox" aria-label={t('table.selectPage')} title={t('table.selectPageTitle')}
              checked={selectable.length > 0 && selectedVisible === selectable.length}
              ref={input => { if (input) input.indeterminate = selectedVisible > 0 && selectedVisible < selectable.length }}
              onChange={event => setMany(selectable, event.target.checked)}
            />
            <span className="wk-head__all">{t('row.selectAll')}</span>
          </label>
        </span>
        {head('name', tc('roster.worker'))}
        {head('status', tc('roster.status'))}
        {head('models', t('table.models'))}
        {head('tps', tc('roster.throughput'))}
        {head('gpu', 'GPU')}
        {head('mem', t('table.memoryShort'))}
        {head('power', tc('telemetry.power'))}
      </div>
      {local && <div className="wk-group" role="rowgroup">{nodeRow(local)}</div>}
      {rows.length === 0 && !local && <p className="dk-empty-text wk-list__empty">{t('table.noMatch')}</p>}
      {groups.filter(group => group.nodes.length > 0).map(group => {
        const groupIds = group.nodes.filter(node => !isSplit(node)).map(node => node.id)
        const groupSelected = groupIds.filter(id => selectedIds.has(id)).length
        const attention = group.nodes.filter(node => reasons.has(node.id)).length
        return (
          <div key={group.key} className="wk-group" role="rowgroup" aria-label={groupBy === 'none' ? undefined : group.label}>
            {groupBy !== 'none' && (
              <div className="wk-group__head" role="presentation">
                <label>
                  <input
                    className="dk-check" type="checkbox" aria-label={t('table.selectGroup', { name: group.label })} disabled={groupIds.length === 0}
                    checked={groupIds.length > 0 && groupSelected === groupIds.length}
                    ref={input => { if (input) input.indeterminate = groupSelected > 0 && groupSelected < groupIds.length }}
                    onChange={event => setMany(groupIds, event.target.checked)}
                  />
                  <h3>{group.label}</h3>
                </label>
                <span className="wk-group__meta" data-warn={attention ? '' : undefined}>
                  {t('row.groupNodes', { count: group.nodes.length })}
                  {attention > 0 && ` · ${t('row.groupAttention', { count: attention })}`}
                  {groupSelected > 0 && ` · ${t('row.groupSelected', { count: groupSelected })}`}
                </span>
              </div>
            )}
            {group.nodes.map(row => (isSplit(row) ? splitRow(row) : nodeRow(row)))}
          </div>
        )
      })}
    </div>
  )
}

// Two lines: the first model, then the second and how many more.
function Models({ agent, models, count, t }) {
  if (agent) return <span className="wk-sub">{t('map.agent')}</span>
  if (!models) return <span className="wk-sub">{count > 0 ? t('row.modelCount', { count }) : ' '}</span>
  if (models.length === 0) return <span className="wk-sub">{t('row.idle')}</span>
  return (
    <>
      <span className="wk-model" title={models[0]}>{models[0]}</span>
      <span className="wk-model wk-model--more" title={models.slice(1).join(', ') || undefined}>
        <span>{models[1] || ' '}</span>{models.length > 2 && <b>+{models.length - 2}</b>}
      </span>
    </>
  )
}

// Used of total, with a meter that is there with or without a reading.
function Memory({ label, memory, percent, dim, sub, t }) {
  const level = percent >= 90 ? ' dk-meter-seg--error' : percent >= 75 ? ' dk-meter-seg--warn' : ''
  return (
    <>
      <Figure label={label} value={memory ? `${gb(memory.used)} / ${gb(memory.total)}` : NO_VALUE} unit={memory ? 'GB' : null} sub={sub} dim={dim} />
      <span
        className="dk-meter wk-meter" data-dim={dim || undefined}
        {...(memory ? { role: 'img', 'aria-label': t('table.memoryAria', { used: formatBytes(memory.used), total: formatBytes(memory.total), percent }) } : { 'aria-hidden': true })}
      >
        {memory && <span className={`dk-meter-seg${level}`} style={cssVars({ '--dk-w': `${percent}%` })} />}
      </span>
    </>
  )
}
