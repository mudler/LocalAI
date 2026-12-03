import { useTranslation } from 'react-i18next'

// A length of time in plain words (minutes, hours), stored in seconds. The
// empty choice is the default of the server, named with its length.
function durationWords(t, s) {
  if (s % 3600 === 0) return t('automations.duration.hours', { count: s / 3600 })
  if (s % 60 === 0) return t('automations.duration.minutes', { count: s / 60 })
  return t('automations.duration.seconds', { count: s })
}

export default function DurationSelect({ id, value, onChange, choices, fallback, testId }) {
  const { t } = useTranslation('agents')
  const all = value && !choices.includes(value) ? [...choices, value].sort((a, b) => a - b) : choices
  return (
    <span className="dk-select-wrap">
      <select id={id} className="dk-select" value={value || ''} data-testid={testId}
        onChange={(e) => onChange(Number(e.target.value) || undefined)}>
        <option value="">{t('automations.duration.default', { value: durationWords(t, fallback) })}</option>
        {all.map((s) => <option key={s} value={s}>{durationWords(t, s)}</option>)}
      </select>
    </span>
  )
}
