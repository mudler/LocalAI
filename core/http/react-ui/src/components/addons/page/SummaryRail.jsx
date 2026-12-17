/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { Button, StatusChip } from '../../ui'
import { allowedLines } from './words'
import { grantLabels, sentToPlaces } from '../../places/placesModel'
import { placeWords } from '../../places/words'

const CHIP = { ready: { tone: 'ok', key: 'setup.state.ready' }, attention: { tone: 'warn', key: 'setup.state.attention' }, unset: { tone: 'idle', key: 'setup.state.unset' } }

export function SetupChip({ state }) {
  const { t } = useTranslation('addons')
  return <StatusChip tone={CHIP[state].tone} label={t(CHIP[state].key)} testId="setup-state" />
}

// What the add-on may do for this person now, as stored, and the way to take
// all of it back.
export default function SummaryRail({ app, setup, state, places }) {
  const { t, i18n } = useTranslation('addons')
  if (setup.status !== 'ready') return null
  const added = grantLabels(places?.data, placeWords(t))
  const all = allowedLines(setup, app, t, i18n.language, places?.data)
  const sent = added.length ? new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(added) : ''
  // Reminders keep their own line: they say what the connections are used for.
  const lines = setup.asks.reminderConnection && sent
    ? [{ id: 'places', icon: 'send', title: t('places.rail'), text: sent }, ...all]
    : sentToPlaces(all, t('places.rail'), sent)
  return (
    <section className="ao-box ao-rail" aria-labelledby="ao-rail-title" data-testid="setup-rail">
      <header className="ao-box__head">
        <h3 id="ao-rail-title" className="ao-box__title">{t('rail.title')}</h3>
        <SetupChip state={state} />
      </header>
      {lines.length === 0
        ? <p className="ao-note">{t('rail.nothing')}</p>
        : (
          <ul className="ao-rail__lines">
            {lines.map(line => (
              <li key={line.id} data-line={line.id}>
                <span className="ao-rail__icon" aria-hidden="true"><Icon name={line.icon} /></span>
                <span className="ao-rail__text"><strong>{line.title}</strong><span className="ao-note">{line.text}</span></span>
              </li>
            ))}
          </ul>
        )}
      <p className="ao-note ao-rail__sees">{t(setup.asks.agent ? (setup.view?.inheritTools ? 'rail.seesToolsFollows' : 'rail.seesTools') : 'rail.sees')}</p>
      {setup.view.delegation && (
        <div><Button size="sm" variant="danger-ghost" icon="close" disabled={setup.busy} onClick={setup.stop} data-testid="delegation-stop">{t('rail.stop')}</Button></div>
      )}
    </section>
  )
}
