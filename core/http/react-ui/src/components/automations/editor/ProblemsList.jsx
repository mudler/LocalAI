import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { problemText } from './bits'

// The problems of an automation. A problem of a step selects that step.
export default function ProblemsList({ problems, onSelect, titleOf }) {
  const { t } = useTranslation('agents')
  if (!problems.length) return <p className="au-ok-line" data-testid="au-no-problems"><Icon name="check-circle" /> {t('automations.problems.none')}</p>
  return (
    <ul className="au-problems" data-testid="au-problems">
      {problems.map((p, i) => (
        <li key={i} data-fatal={p.fatal || undefined}>
          <Icon name={p.fatal ? 'alert-circle' : 'warning'} />
          {p.step ? (
            <button type="button" className="au-problems__go" onClick={() => onSelect(p.step)}>
              <b>{titleOf(p.step)}</b> {problemText(p, t, titleOf)}
            </button>
          ) : <span>{problemText(p, t, titleOf)}</span>}
        </li>
      ))}
    </ul>
  )
}
