import { useOutletContext } from 'react-router-dom'
import { useLogModels } from '../../../hooks/useLogModels'
import LogViewer from '../../logs/LogViewer'
import { PageLoading } from '../../ui'

// The backend's own output for this model, on this server and on its workers,
// in the viewer of the Logs page.
export default function LogsTab({ view }) {
  const { t, id } = view
  const { addToast } = useOutletContext() || {}
  const { model, cluster, ready, refresh } = useLogModels({ model: id })
  return (
    <div className="modelpage-logs" data-testid="model-page-logs">
      <div className="modelpage-section-head">
        <h2 className="modelpage-section-title">{t('page.tabs.logs')}</h2>
        <span className="modelpage-section-note">{t('page.logs.note')}</span>
      </div>
      {ready
        ? <LogViewer heading={false} modelId={id} model={model} cluster={cluster} refresh={refresh} addToast={addToast} />
        : <div className="loading-center"><PageLoading /></div>}
    </div>
  )
}
