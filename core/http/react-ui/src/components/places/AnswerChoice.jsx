/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// Who may answer the questions and buttons that the add-on posts in a place.
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Callout } from '../ui'
import { ANSWERS } from './placesModel'

export default function AnswerChoice({ value, onChange, disabled, label }) {
  const { t } = useTranslation('addons')
  const name = useId()
  return (
    <fieldset className="pp-answer" disabled={disabled} data-testid="place-answer">
      <legend>{t('places.answer.title')}<span className="visually-hidden"> {label}</span></legend>
      {ANSWERS.map((a) => (
        <label key={a} className="dk-choice pp-choice">
          <input type="radio" className="dk-radio" name={name} value={a} checked={value === a} onChange={() => onChange(a)} data-testid={`place-answer-${a}`} />
          <span className="pp-choice__text">
            <span>{t(`places.answer.${a}`)}</span>
            <span className="pp-hint">{t(`places.answer.${a}Help`)}</span>
          </span>
        </label>
      ))}
      {value === 'everyone' && <Callout tone="warn">{t('places.answer.everyoneWarn')}</Callout>}
    </fieldset>
  )
}
