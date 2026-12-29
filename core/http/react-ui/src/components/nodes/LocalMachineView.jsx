/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import HostOverview from './HostOverview'
import LocalRunningModels from './LocalRunningModels'
import { useLocalMachine } from '../../hooks/useLocalMachine'
import { hostAsNode } from '../../utils/localHost'
import { readTelemetry } from '../../utils/nodeTelemetry'
import { summarizeHistory } from '../../utils/readings'
import { memoryOf } from '../../utils/swarm'
import { useReadingClock, useTelemetryHistory } from '../../hooks/useTelemetryHistory'
import { useChartWindow } from '../../hooks/useChartWindow'
import LiveThroughput from '../swarm/LiveThroughput'
import WindowPicker from '../swarm/WindowPicker'
import DaysHistory from '../swarm/DaysHistory'
import { Button, Tabs, TabPanel } from '../ui'
import { FigureRow, MachineBand, rateFigures } from '../swarm/MachineBand'
import { summarizeFleet } from '../../utils/nodeFleet'
import { appendReading, cpuReading } from '../../utils/traffic'
import { ownModels } from '../../utils/localPlacement'
import PercentChart from '../traffic/PercentChart'
import '../../pages/traffic.css'
import '../../pages/operate.css'
import '../../pages/workers.css'

// What the Nodes route shows when distributed mode is off: the host, the last
// hour of what it does and what is loaded on it, laid out as the page of a
// worker is. The host is treated as a fleet of one so the capacity readings
// match what a cluster operator sees. When the worker pool cannot start and the server
// says why, the reason shows in one line.
// `extra` is shown below, for example the model-split workers that lend this
// machine their memory. `addWorker` offers the first worker to a pool that has
// none; `back` leads to the roster of a pool that has some, and `rule` then
// says when this machine loads a model. `controller` is the view of a
// distributed frontend: it is not a worker, so it has readings only, and lists
// models just when it has loaded some.
export default function LocalMachineView({ addToast, poolReason, extra, addWorker = false, back = false, rule = false, controller = false }) {
  const { t } = useTranslation('operate')
  const { t: tc } = useTranslation('cluster')
  const { t: ts } = useTranslation('swarm')
  const { t: tt } = useTranslation('traffic')
  const machine = useLocalMachine()
  // The server keeps no CPU history: the chart is the readings of this page.
  const [cpu, setCpu] = useState([])
  useEffect(() => {
    if (machine.resources) setCpu(samples => appendReading(samples, cpuReading(machine.resources), Date.now()))
  }, [machine.resources])
  const summary = useMemo(() => {
    const node = hostAsNode(machine.resources)
    return summarizeFleet(node ? [node] : [])
  }, [machine.resources])

  // The same readings as a worker page, from this server: the optional
  // telemetry of GET /api/resources and the last hour of it.
  const history = useTelemetryHistory('local')
  const charts = useChartWindow('local', history)
  const [params, setParams] = useSearchParams()
  // A distributed frontend stores no history of its own machine.
  const tab = !controller && params.get('tab') === 'history' ? 'history' : 'now'
  const setTab = value => setParams(current => {
    const next = new URLSearchParams(current)
    if (value === 'now') next.delete('tab')
    else next.set('tab', value)
    return next
  }, { replace: true })
  const now = useReadingClock(Boolean(machine.resources?.telemetry?.live))
  const reading = readTelemetry(machine.resources, { now })
  const memory = memoryOf(hostAsNode(machine.resources) || {})
  const hour = history === undefined ? undefined : summarizeHistory(history)
  const untimed = Boolean(hour && !hour.seen.tps && hour.untimed)
  const figures = [
    ...rateFigures({ reading, history, down: false, t: tc, now }),
    { id: 'loaded', label: tc('figure.loaded'), value: machine.state === 'loaded' ? String(machine.rows.length) : '' },
  ]

  return (
    <div className="page op-page op-machine wk-detail" data-testid="local-machine">
      <header className="op-machine__head">
        <div>
          <h1 className="op-status__title">{t(controller ? 'machine.controllerTitle' : 'machine.title')}</h1>
          <p className="op-status__sub">{t(controller ? 'machine.controllerSubtitle' : 'machine.subtitle')}</p>
          {rule && (
            <p className="op-status__sub" data-testid="machine-rule">
              {ts('localMachine.rule')}{' '}
              <Link className="dk-link" to="/app/settings?group=swarm#settings-field-local_inference">{ts('eviction.change')}</Link>
            </p>
          )}
        </div>
        <div className="op-machine__acts">
          {back && <Button icon="arrow-left" to="/app/nodes" data-testid="back-to-workers">{t('nav:items.nodes')}</Button>}
          {addWorker && <Button variant="primary" icon="plus" to="/app/nodes/add" data-testid="add-worker">{tc('page.add')}</Button>}
          {!controller && <Button icon="share" to="/app/nodes/join" data-testid="join-instance">{tc('page.join')}</Button>}
        </div>
      </header>
      {poolReason && <p className="op-status__sub" data-testid="pool-reason">{t('machine.poolUnavailable', { reason: poolReason })}</p>}
      {!controller && (
        <Tabs
          label={tc('history.tabs')} idPrefix="machine" value={tab} onChange={setTab}
          items={[{ id: 'now', label: tc('history.now') }, { id: 'history', label: tc('history.tab') }]}
        />
      )}
      {tab === 'history' ? (
        <TabPanel idPrefix="machine" value="history" flush>
          <DaysHistory source="local" />
        </TabPanel>
      ) : (
        <TabPanel idPrefix="machine" value="now" flush className="wk-section wk-machine__now">
          <LiveThroughput reading={reading} history={history} now={now} />
          <WindowPicker value={charts.window} onChange={charts.setWindow} stored={charts.stored} />
          <MachineBand reading={reading} memory={memory} history={history} plotted={charts.plotted} window={charts.window} now={now} host />
          <FigureRow items={figures} label={tc('telemetry.label')} />
          {(!controller || ownModels(machine.rows).length > 0) && <LocalRunningModels machine={machine} addToast={addToast} untimed={untimed} />}
          <HostOverview summary={summary} models={machine.rows} ramTotal={machine.resources?.ram?.total} resources={machine.resources} />
          {machine.resources?.cpu?.logical_cores > 0 && <PercentChart testId="cpu-chart" title="CPU" sub={tt('chart.cpuSub')} samples={cpu} series={2} />}
          {extra}
        </TabPanel>
      )}
    </div>
  )
}
