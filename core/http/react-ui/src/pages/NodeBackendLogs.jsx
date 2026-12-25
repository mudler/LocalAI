/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link, useLocation, useNavigate, useOutletContext, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import AdminPage from '../components/admin/AdminPage'
import Icon from '../components/Icon'
import LogViewer from '../components/logs/LogViewer'
import { EmptyState, LoadError, PageLoading } from '../components/ui'
import { useLogModels } from '../hooks/useLogModels'
import { workerPath } from '../utils/entityLinks'
import './operate.css'

// The log of one model on one worker. The model in the address can name one
// replica ("qwen3#0"); without a number the worker merges its replicas.
export default function NodeBackendLogs() {
  const { nodeId, modelId = '' } = useParams()
  const { t } = useTranslation('swarm')
  const { t: to } = useTranslation('operate')
  const { addToast } = useOutletContext() || {}
  const navigate = useNavigate()
  const { search } = useLocation()
  const [, name, number] = /^(.*?)(?:#(\d+))?$/.exec(modelId)
  const { model, nodes, ready, error, refresh } = useLogModels({ model: name })
  const worker = nodes.find(n => n.id === nodeId)?.name || nodeId

  if (!nodeId || !name) {
    return (
      <AdminPage width="wide" className="op-page" title={to('logs.title')}>
        <EmptyState icon="terminal" title={t('nodeLogs.noneTitle')} body={<>{t('nodeLogs.noneBefore')} <Link to="/app/nodes" className="dk-link">{t('nodeLogs.noneLink')}</Link>.</>} />
      </AdminPage>
    )
  }
  return (
    <AdminPage width="wide" className="op-page logs-page" title={<span className="dk-mono">{name}</span>} supporting={t('nodeLogs.supporting', { node: worker })}>
      <Link className="dk-link logs-back" to={workerPath(nodeId)}><Icon name="arrow-left" /> {worker}</Link>
      {error && !ready ? (
        <LoadError nothingChanged={false} title={to('logs.listFailed')} onRetry={refresh}>{error.message}</LoadError>
      ) : !ready ? (
        <div className="loading-center"><PageLoading /></div>
      ) : (
        <LogViewer
          key={`${nodeId}/${name}`} heading={false} cluster
          modelId={name} model={model} nodeId={nodeId} nodeName={worker}
          replica={number === undefined ? null : Number(number)}
          onReplica={n => navigate(`/app/node-backend-logs/${encodeURIComponent(nodeId)}/${encodeURIComponent(n === null ? name : `${name}#${n}`)}${search}`, { replace: true })}
          refresh={refresh} addToast={addToast}
        />
      )}
    </AdminPage>
  )
}
