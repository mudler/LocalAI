/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { WINDOWS } from '../../utils/history'
import { Segmented } from '../ui'

// The window the four charts of a machine cover. A server that stores no
// history offers the hour alone, and says why.
export default function WindowPicker({ value, onChange, stored = true }) {
  const { t } = useTranslation('cluster')
  return (
    <div className="wk-window" data-testid="window-picker">
      {!stored && <p className="wk-window__note">{t('window.hourOnly')}</p>}
      <Segmented
        mode="radio" label={t('window.label')} value={value} onChange={onChange} itemTestId="window-"
        options={WINDOWS.map(w => ({ id: w.id, label: t(`window.short.${w.id}`), disabled: !stored && w.id !== '1h' }))}
      />
    </div>
  )
}
