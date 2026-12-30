/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, LoadError } from '../ui'
import { AppIcon, Fact } from './AddonBits'
import { PurgeDialog, RecoveryNotice } from './RecoveryPanel'
import { formatBytes, localizedText } from './addonState'
import { purgeBody, recoveryErrorKey } from './recoveryState.js'
import { useRecoveryRun } from './useRecoveryRun'

// The data that uninstalls kept, for administrators. An installed add-on has
// its purge on its own page; one that is gone has no page, so its data is
// purged here, with the same dialog. The owner decides what is listed.
// `revision` changes when the installed add-ons do: the list is read again.
export default function RetainedData({ api, revision }) {
  const { t, i18n } = useTranslation('addons')
  const [state, setState] = useState({ addons: [], error: null })
  const [reload, setReload] = useState(0)
  const [purging, setPurging] = useState(null)
  const refresh = useCallback(() => setReload(n => n + 1), [])
  const { run, working, notice } = useRecoveryRun(refresh)

  useEffect(() => {
    const ctl = new AbortController()
    api.recovery.retained(ctl.signal)
      .then(addons => { if (!ctl.signal.aborted) setState({ addons, error: null }) })
      .catch(error => { if (!ctl.signal.aborted && error.name !== 'AbortError') setState(s => ({ ...s, error })) })
    return () => ctl.abort()
  }, [api, reload, revision])

  const { addons, error } = state
  if (addons.length === 0 && !error && !notice) return null
  return (
    <section className="ao-group" aria-labelledby="ao-retained" data-testid="retained-data">
      <h2 className="ao-group__title" id="ao-retained">{t('retained.title')}</h2>
      {addons.length > 0 && <p className="ao-quiet">{t('retained.lead')}</p>}
      <RecoveryNotice notice={notice} />
      {error && <LoadError title={t(`recovery.errors.${recoveryErrorKey(error)}`)} testId="retained-error" onRetry={refresh} />}
      {addons.length > 0 && (
        <ul className="ao-recovery__list">
          {addons.map(a => {
            const name = localizedText(a, 'title', i18n.language) || a.id
            return (
              <li key={a.id} className="ao-recovery__item ao-retained" data-app={a.id} data-has-data={a.hasData}>
                <AppIcon id={a.id} name={name} />
                <div className="ao-retained__text">
                  <div className="ao-retained__name"><strong>{name}</strong> <span className="ao-mono ao-quiet">{a.id}</span></div>
                  <div className="ao-facts">
                    {a.hasData && <Fact icon="database">{t('retained.data', { size: formatBytes(a.storage?.bytes) })}{a.storage?.truncated ? ` ${t('manage.atLeast')}` : ''}</Fact>}
                    {a.backups > 0 && <Fact icon="save">{t('retained.backups', { count: a.backups, size: formatBytes(a.backupBytes) })}</Fact>}
                    {a.previousCopies > 0 && <Fact icon="refresh">{t('retained.copies', { count: a.previousCopies })}</Fact>}
                    {a.version && <Fact icon="tag">{t('apps.version', { version: a.version })}</Fact>}
                    {a.sourceId && <Fact icon="store">{[a.sourceId, a.channel].filter(Boolean).join(' · ')}</Fact>}
                  </div>
                  {!a.hasData && <p className="ao-quiet">{t('retained.noData')}</p>}
                </div>
                <Button size="sm" variant="danger-ghost" icon="trash" disabled={Boolean(working)} busy={working === `purge:${a.id}`}
                  aria-label={t('retained.deleteNamed', { name })} onClick={() => setPurging(a)}>
                  {t('retained.delete')}
                </Button>
              </li>
            )
          })}
        </ul>
      )}
      {purging && (
        <PurgeDialog t={t} addon={{ id: purging.id }} kept={purging}
          onCancel={() => setPurging(null)}
          onConfirm={(scope) => {
            const { id } = purging
            setPurging(null)
            run(`purge:${id}`, (operationId) => api.recovery.purge(id, purgeBody({ operationId, addonId: id, scope })), () => t('recovery.purged'))
          }} />
      )}
    </section>
  )
}
