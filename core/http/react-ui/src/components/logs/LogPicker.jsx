/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { modelLogsPath } from '../../utils/entityLinks'
import { clockOf } from '../../utils/logLines'
import { groupLogModels } from '../../utils/logModels'
import Icon from '../Icon'
import { SearchField } from '../ui'

const ICON = { failed: 'alert-circle', crashed: 'alert-circle', loaded: 'check-circle', offline: 'plug-off', stopped: 'stop', idle: 'circle' }

// The models that have a log or a failed load, grouped by state.
// `storage` says whether the logs of this server survive a restart. In a cluster
// the models run on the workers, and each worker has its own options.
export default function LogPicker({ models, current, cluster, storage }) {
  const { t } = useTranslation('operate')
  const [find, setFind] = useState('')
  const groups = useMemo(() => groupLogModels(models, find), [models, find])
  const today = clockOf(Date.now()).day

  const sub = m => {
    const where = m.copies.filter(c => (m.failed + m.crashed + m.loaded > 0 ? c.state === m.state : true))
    return [
      m.crashed > 0 && m.state !== 'crashed' ? t('logs.state.crashed') : '',
      m.failed > 0 && m.wanted > 1 ? t('logs.failingOn', { failed: m.failed, count: m.wanted }) : ['failed', 'crashed', 'loaded', 'offline'].includes(m.state) ? '' : t(`logs.state.${m.state}`),
      m.backend,
      !cluster || (m.failed > 0 && m.wanted > 1) ? '' : where.length > 1 ? t('logs.workers', { count: where.length }) : where[0].nodeId ? where[0].name : t('logs.thisServer'),
    ].filter(Boolean).join(' · ')
  }

  return (
    <nav className="lp" aria-label={t('logs.title')} data-testid="logs-processes">
      <SearchField value={find} onChange={setFind} label={t('logs.find')} testId="logs-find" />
      {groups.map(group => (
        <section key={group.id} className="lp-group" data-group={group.id}>
          <h2>{t(group.id === 'offline' ? 'logs.state.offline' : `logs.group.${group.id}`)}<span>{group.models.length}</span></h2>
          <ul>
            {group.models.map(m => {
              const at = m.endedAt ? clockOf(Date.parse(m.endedAt)) : null
              return (
                <li key={m.id}>
                  <Link className="lp-item" to={modelLogsPath(m.id)} aria-current={m.id === current ? 'page' : undefined} data-state={m.state}>
                    <Icon name={ICON[m.failed + m.crashed > 0 ? 'failed' : m.state]} className="lp-item__icon" data-tone={m.failed + m.crashed > 0 ? 'error' : m.state === 'loaded' ? 'ok' : undefined} />
                    <span className="lp-item__text">
                      <span className="lp-item__name dk-mono">{m.id}</span>
                      <span className="lp-item__sub">{sub(m)}</span>
                    </span>
                    {(m.state === 'failed' || m.state === 'crashed') && at && <time dateTime={m.endedAt} className="lp-item__when">{at.day === today ? at.time.slice(0, 5) : at.day.slice(5)}</time>}
                  </Link>
                </li>
              )
            })}
          </ul>
        </section>
      ))}
      {groups.length === 0 && <p className="lp-none">{t('logs.findNone')}</p>}
      {storage && (
        <p className="lp-kept" data-testid="logs-storage">
          {cluster ? t('logs.storage.workers') : storage.error ? t('logs.storage.error', { message: storage.error })
            : storage.persisted ? t('logs.storage.kept', { count: storage.retention_days, size: storage.max_size_mb }) : t('logs.storage.memory')}
        </p>
      )}
    </nav>
  )
}
