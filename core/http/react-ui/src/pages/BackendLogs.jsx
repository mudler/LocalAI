/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link, useOutletContext, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import AdminPage from '../components/admin/AdminPage'
import Icon from '../components/Icon'
import LogPicker from '../components/logs/LogPicker'
import LogViewer from '../components/logs/LogViewer'
import { Button, EmptyState, LoadError, PageLoading } from '../components/ui'
import { useLogModels } from '../hooks/useLogModels'
import { useNarrow } from '../hooks/useNarrow'
import { groupLogModels } from '../utils/logModels'
import './operate.css'

// What each model printed, and why a model did not start. The models are on the
// left and the log of one of them on the right; a phone shows one of the two.
// Without a model in the address the page opens the first of the list, which is
// one that did not start when there is one.
export default function BackendLogs() {
  const { modelId } = useParams()
  const { t } = useTranslation('operate')
  const { addToast } = useOutletContext() || {}
  const narrow = useNarrow('(max-width: 900px)')
  const { models, cluster, storage, ready, error, refresh } = useLogModels({ model: modelId })
  const current = modelId || (narrow ? '' : groupLogModels(models)[0]?.models[0]?.id)

  return (
    <AdminPage
      width="wide" className="op-page logs-page" data-picked={Boolean(modelId)}
      title={t('logs.title')} supporting={cluster ? t('logs.supportingCluster') : t('logs.supporting')}
    >
      {error && !ready ? (
        <LoadError nothingChanged={false} title={t('logs.listFailed')} onRetry={refresh}>{error.message}</LoadError>
      ) : !ready ? (
        <div className="loading-center"><PageLoading /></div>
      ) : models.length === 0 && !modelId ? (
        <EmptyState
          icon="terminal" title={t('logs.noProcessesTitle')} body={t('logs.noProcessesBody')} testId="logs-processes"
          actions={<Button variant="primary" to="/app/models?view=installed">{t('logs.noProcessesLink')}</Button>}
        />
      ) : (
        <div className="logs-cols">
          {!(narrow && modelId) && <LogPicker models={models} current={current} cluster={cluster} storage={storage} />}
          {current && (
            <div className="logs-view">
              {narrow && <Link className="dk-link logs-back" to="/app/backend-logs"><Icon name="arrow-left" /> {t('logs.allLogs')}</Link>}
              <LogViewer key={current} modelId={current} model={models.find(m => m.id === current) || null} cluster={cluster} refresh={refresh} addToast={addToast} />
            </div>
          )}
        </div>
      )}
    </AdminPage>
  )
}
