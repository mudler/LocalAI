/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import HomeUndoToast from '../home/HomeUndoToast'
import { CANCEL_UNDO_MS } from '../../hooks/useUndoableCancel'

// The toast of a cancel that waits for its undo window (useUndoableCancel).
export default function CancelUndo({ undo }) {
  const { t } = useTranslation('operate')
  if (!undo.waitingFor) return null
  return (
    <HomeUndoToast
      key={undo.waitingFor.jobID}
      message={t('activity.cancellingToast', { name: undo.waitingFor.name })}
      undoLabel={t('activity.undo')}
      dismissLabel={t('activity.cancelNow')}
      duration={CANCEL_UNDO_MS}
      testId="activity-undo-toast"
      onUndo={undo.undo}
      onExpire={undo.commit}
    />
  )
}
