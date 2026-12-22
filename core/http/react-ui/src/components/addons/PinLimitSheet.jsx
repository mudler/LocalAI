/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'

// Says why a pin was refused: limit is 'own', 'admin' or '' (nothing to say).
export default function PinLimitSheet({ limit, onClose }) {
  const { t } = useTranslation('addons')
  if (!limit) return null
  return (
    <SideSheet title={t(limit === 'admin' ? 'drawer.adminLimitTitle' : 'drawer.limitTitle')} onClose={onClose} closeLabel={t('drawer.close')} testId="pin-limit">
      <p>{t(limit === 'admin' ? 'drawer.adminLimitBody' : 'drawer.limitBody')}</p>
    </SideSheet>
  )
}
