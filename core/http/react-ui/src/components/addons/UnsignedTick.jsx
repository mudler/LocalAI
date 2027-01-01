import { useTranslation } from 'react-i18next'

// The box of an unsigned package that asks for control of the instance. A
// locked deployment shows none: nobody can confirm there.
export default function UnsignedTick({ checked, onChange, testId, theme = false }) {
  const { t } = useTranslation('addons')
  return (
    <p>
      <label>
        <input type="checkbox" className="dk-check" checked={checked} onChange={(e) => onChange(e.target.checked)} data-testid={testId} />
        {' '}{t(theme ? 'file.unsignedThemeAck' : 'file.unsignedControlAck')}
      </label>
    </p>
  )
}
