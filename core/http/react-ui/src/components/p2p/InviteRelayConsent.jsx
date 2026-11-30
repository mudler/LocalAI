import { useId } from 'react'
import { useTranslation } from 'react-i18next'

export default function InviteRelayConsent({ checked, onChange, disabled }) {
  const { t } = useTranslation('p2p')
  const hint = useId()
  return (
    <div className="dk-field">
      <label>
        <input type="checkbox" className="dk-check" checked={checked} disabled={disabled} onChange={e => onChange(e.target.checked)} aria-describedby={hint} />
        {' '}{t('share.allowOpenRelay')}
      </label>
      <p className="dk-hint" id={hint}>{t('share.allowOpenRelayHint')}</p>
    </div>
  )
}
