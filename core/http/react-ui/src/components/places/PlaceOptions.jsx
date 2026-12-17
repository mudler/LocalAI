/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// What can be said about one picked or added place: who may answer, the
// verification it needs, a test, and taking it back.
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import { asksWhoAnswers } from './placesModel'
import AnswerChoice from './AnswerChoice'
import VerifyPerson from './VerifyPerson'
import TestButton from './TestButton'

export default function PlaceOptions({ place, label, binding, grant, answer, need, disabled, onAnswer, onTest, onVerified, onRemove }) {
  const { t } = useTranslation('addons')
  return (
    <div className="pp-options">
      {asksWhoAnswers(place) && (
        <>
          <AnswerChoice value={answer} onChange={onAnswer} disabled={disabled} label={label} />
          {binding && <VerifyPerson binding={binding} need={need} onChanged={onVerified} />}
        </>
      )}
      <div className="pp-options__actions">
        {place.type !== 'inbox' && <TestButton place={place.id} label={label} onTest={onTest} />}
        {grant && onRemove && (
          <Button size="sm" variant="danger-ghost" icon="trash" disabled={disabled} onClick={onRemove} aria-label={t('places.remove.named', { place: label })} data-testid="place-remove">{t('places.remove.action')}</Button>
        )}
      </div>
    </div>
  )
}
