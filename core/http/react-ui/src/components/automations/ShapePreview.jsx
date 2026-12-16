import { useTranslation } from 'react-i18next'

// The shape of an automation: a start and what it does, or a start and
// several steps for a workflow.
export default function ShapePreview({ does }) {
  const { t } = useTranslation('agents')
  const label = t('automations.list.shape', { what: t(`automations.does.${does}`) })
  if (does === 'flow') {
    return (
      <svg className="au-shape" width="26" height="10" viewBox="0 0 26 10" role="img" aria-label={label}>
        <line x1="4" y1="5" x2="22" y2="5" />
        <circle className="au-shape__start" cx="4" cy="5" r="2.5" />
        <circle className="au-shape__agent" cx="13" cy="5" r="2.5" />
        <circle className="au-shape__note" cx="22" cy="5" r="2.5" />
      </svg>
    )
  }
  return (
    <svg className="au-shape" width="26" height="10" viewBox="0 0 26 10" role="img" aria-label={label}>
      <line x1="5" y1="5" x2="21" y2="5" />
      <circle className="au-shape__start" cx="5" cy="5" r="3" />
      <circle className={does === 'ask' ? 'au-shape__agent' : 'au-shape__note'} cx="21" cy="5" r="3" />
    </svg>
  )
}
