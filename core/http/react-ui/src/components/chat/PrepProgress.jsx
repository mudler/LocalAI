import { useTranslation } from 'react-i18next'
import { cssVars } from '../../utils/modelLedger'
import './prepprogress.css'

// What an add-on is preparing while something waits for it: the name on one
// line with the percentage, and the kit's progress bar under it. A percent that
// is not a number means the end is not known, so the bar moves without a value.
export default function PrepProgress({ label, percent, className = '', testId = 'prep-progress' }) {
  const { i18n } = useTranslation()
  const known = Number.isFinite(percent)
  return (
    <div className={`prep-progress ${className}`} data-testid={testId}>
      <div className="prep-progress__head">
        <span className="prep-progress__label" title={label}>{label}</span>
        {known && (
          <span className="prep-progress__pct" aria-hidden="true">
            {new Intl.NumberFormat(i18n.language, { style: 'percent' }).format(percent / 100)}
          </span>
        )}
      </div>
      <div
        className={`dk-progress prep-progress__bar${percent === 100 ? ' dk-progress--ok' : ''}`}
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={known ? percent : undefined}
        data-indeterminate={known ? undefined : ''}
      >
        <span className="dk-progress-bar" style={known ? cssVars({ '--dk-value': `${percent}%` }) : undefined} />
      </div>
    </div>
  )
}
