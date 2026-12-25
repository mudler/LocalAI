import { useTranslation } from 'react-i18next'
import BackgroundSheet from '../wellknown/BackgroundSheet'
import { useWellKnown } from '../../hooks/useWellKnown'
import { saveUi } from '../../utils/saveUi'

// The background sheet for the Home background only (ui.json, homeBackground).
// It reads the value that is kept, and saves the choice the same way the
// settings do, so the two never disagree. The panel's Background row opens it.
//
//   onClose()          the sheet was closed, with or without a choice
//   onError(message)   the choice could not be kept
export default function HomeBackgroundSheet({ onClose, onError }) {
  const { t } = useTranslation('workspace')
  const ui = useWellKnown('ui')
  const raw = ui.doc?.data?.homeBackground
  const value = raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : {}
  const apply = async (next) => {
    onClose()
    const err = await saveUi({ homeBackground: next })
    if (err) onError?.(t('wellKnown.saveFailed'))
  }
  return <BackgroundSheet bgKey="homeBackground" value={value} testPrefix="wk-bg" onClose={onClose} onApply={apply} />
}
