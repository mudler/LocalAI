/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import ConfirmDialog from '../ConfirmDialog'
import { Callout } from '../ui'
import { previousVersionsApi } from '../../utils/api'
import { shortVersion } from '../../utils/changes'
import { formatBytes } from '../../utils/format'
import { nodesLeft } from '../../utils/previousVersions'

// Asks before a roll back: which version comes back, what stops, what is
// downloaded or lost, which nodes stay as they are, and that automatic updates
// then leave it alone. `kept` is an item of GET /api/previous-versions.
//
//   onStarted()  the server took it
//   onFailed()   it refused: what is kept may have changed
export default function RollBackDialog({ kept, onStarted, onFailed, onClose }) {
  const { t } = useTranslation('changes')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const { name, kind } = kept
  const from = shortVersion(kept.current)
  const to = shortVersion(kept.version)
  const left = nodesLeft(kept)
  const start = async () => {
    setPending(true)
    setError('')
    try {
      await previousVersionsApi.rollBack(kind, name)
      onStarted()
    } catch (err) {
      const code = err.body?.code
      setError(code === 'run_active' ? t('rollback.runActive') : t('rollback.refused', { message: err.body?.error || err.message }))
      setPending(false)
      onFailed()
    }
  }
  return (
    <ConfirmDialog
      open
      title={t(kept.newer ? 'rollback.undoTitle' : 'rollback.title', { name })}
      confirmLabel={t(kept.newer ? 'rollback.undo' : 'rollback.action')}
      pendingLabel={t('rollback.starting')}
      pending={pending}
      onConfirm={start}
      onCancel={onClose}
      message={(
        <div className="cg-rollback" data-testid="rollback-dialog">
          <p>{from && to && from !== to ? t('rollback.versions', { name, from, to }) : t('rollback.versionsUnknown', { name })}</p>
          <p>{t(`rollback.what.${kind}`)}</p>
          {kept.download && (
            <p data-testid="rollback-download">{kept.download_size > 0 ? t('rollback.download', { size: formatBytes(kept.download_size) }) : t('rollback.downloadUnknown')}</p>
          )}
          <p>{t(kept.newer ? 'rollback.holdEnds' : 'rollback.hold')}</p>
          {kept.config_edited && <Callout tone="warn" testId="rollback-edited">{t('rollback.edited')}</Callout>}
          {left.length > 0 && (
            <Callout tone="warn" title={t('rollback.nodesLeft')} testId="rollback-nodes">
              {left.map(({ state, names }) => <p key={state}>{t(`rollback.node.${state}`, { names: names.join(', ') })}</p>)}
            </Callout>
          )}
          {error && <Callout tone="error" role="alert" testId="rollback-error">{error}</Callout>}
        </div>
      )}
    />
  )
}
