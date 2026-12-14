/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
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
import { Tabs, TabPanel } from '../ui'
import { FigureRow, MachineBand, rateFigures } from '../swarm/MachineBand'
import { summarizeFleet } from '../../utils/nodeFleet'
import Icon from '../Icon'
import '../../pages/operate.css'
import '../../pages/workers.css'

// What the Nodes route shows when distributed mode is off: the host, the last
// hour of what it does and what is loaded on it, laid out as the page of a
// worker is. The host is treated as a fleet of one so the capacity readings
// match what a cluster operator sees. The setup for more than one machine stays
// behind a button, since most single-node installs are single-node on purpose.
// `extra` is shown below, for example the model-split workers that lend this
// machine their memory.
export default function LocalMachineView({ addToast, scaleOut, extra }) {
  const { t } = useTranslation('operate')
  const { t: tc } = useTranslation('cluster')
  const machine = useLocalMachine()
  const [showScaleOut, setShowScaleOut] = useState(false)
  const summary = useMemo(() => {
    const node = hostAsNode(machine.resources)
    return summarizeFleet(node ? [node] : [])
  }, [machine.resources])

  // The same readings as a worker page, from this server: the optional
  // telemetry of GET /api/resources and the last hour of it.
  const history = useTelemetryHistory('local')
  const charts = useChartWindow('local', history)
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') === 'history' ? 'history' : 'now'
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
          <h1 className="op-status__title">{t('machine.title')}</h1>
          <p className="op-status__sub">{t('machine.subtitle')}</p>
        </div>
        <button
          type="button"
          className="dk-btn dk-btn--secondary"
          aria-expanded={showScaleOut}
          onClick={() => setShowScaleOut(value => !value)}
        >
          <Icon name="plus" /> {showScaleOut ? t('machine.hideScaleOut') : t('machine.scaleOut')}
        </button>
      </header>
      {showScaleOut && scaleOut}
      <Tabs
        label={tc('history.tabs')} idPrefix="machine" value={tab} onChange={setTab}
        items={[{ id: 'now', label: tc('history.now') }, { id: 'history', label: tc('history.tab') }]}
      />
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
          <LocalRunningModels machine={machine} addToast={addToast} untimed={untimed} />
          <HostOverview summary={summary} models={machine.rows} ramTotal={machine.resources?.ram?.total} resources={machine.resources} />
          {extra}
        </TabPanel>
      )}
    </div>
  )
}
