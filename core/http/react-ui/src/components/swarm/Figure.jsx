import { NO_VALUE } from '../../utils/nodeTelemetry'

// A value with its second line. It is always two lines of fixed height,
// whatever the state of the reading, so nothing moves when a value comes or
// goes. `dim` marks a value that is not of now, `level` a threshold.
export default function Figure({ value, unit, sub, dim, level, title, label, testId, state }) {
  return (
    <span className="wk-fig" data-dim={dim || value === NO_VALUE || undefined} data-level={level || undefined} data-state={state} title={title} data-testid={testId}>
      {label && <span className="wk-fig__label">{label}</span>}
      <span className="wk-fig__value">{value}{unit && <small>{unit}</small>}</span>
      <span className="wk-fig__sub" title={sub || undefined}>{sub || ' '}</span>
    </span>
  )
}
