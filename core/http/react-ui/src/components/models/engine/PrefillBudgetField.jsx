import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Segmented } from '../../ui'
import Icon from '../../Icon'
import { useLoadedModel } from '../../../hooks/useLoadedModel'
import { readItem, validate } from '../../../utils/engineSettings'
import { PREFILL_OFF, PREFILL_ON, prefillChoice, prefillDefault, prefillTokens } from '../../../utils/prefillBudget'
import { fieldLabel } from './labels'
// eslint-disable-next-line no-unused-vars
import MoreText from './MoreText'

// The prefill budget of llama.cpp in plain words: one choice that says what
// it does for the people chatting, with the default shown as what it resolves
// to (from the loaded model when it reported it), and the tokens per step in
// a number box for experts while it is on.
export default function PrefillBudgetField({ item, schema, model, values, onWrite, onValidity, readOnly }) {
  const { t } = useTranslation('modelEditor')
  const { defaults } = useLoadedModel(model)
  const value = readItem(values, item)
  const id = `rt-${item.id.replace(/\./g, '-')}`
  const current = prefillChoice(item, value)
  const automatic = prefillDefault(schema, values, item, defaults)
  const on = current === PREFILL_ON || (current === '' && automatic === 'on')

  const tokens = prefillTokens(item, value)
  const [text, setText] = useState(tokens)
  const [error, setError] = useState(null)
  const editing = useRef(false)
  useEffect(() => {
    if (!editing.current) { setText(tokens); setError(null) }
  }, [tokens])
  useEffect(() => { onValidity?.(item.id, !error) }, [error, item.id, onValidity])
  useEffect(() => () => onValidity?.(item.id, true), [item.id, onValidity])

  // An empty box goes back to what was chosen before the number was typed:
  // the default, or On with the adaptive budget.
  const before = useRef('')
  const type = (next) => {
    if (!editing.current) before.current = value === undefined ? '' : PREFILL_ON
    editing.current = true
    setText(next)
    if (String(next).trim() === '') {
      setError(null)
      onWrite(item, before.current === '' ? undefined : PREFILL_ON)
      return
    }
    // Only a whole number here: the named values are the choices above.
    const got = /^\s*\d+\s*$/.test(next) ? validate(item, next) : { ok: false, error: 'notInteger' }
    if (got.ok) {
      setError(null)
      onWrite(item, got.value)
    } else {
      setError(t(`engineSettings.errors.${got.error}`, got.params || {}))
    }
  }

  const options = [
    { id: '', label: t('engineSettings.defaultIs', { value: t(`engineSettings.${automatic}`) }) },
    { id: PREFILL_ON, label: t('engineSettings.on') },
    { id: PREFILL_OFF, label: t('engineSettings.off') },
  ]
  const hintId = `${id}-hint`
  const errorId = `${id}-error`
  return (
    <div className="dk-field rt-field" data-testid={`${id}-field`}>
      <span className="dk-label" id={`${id}-label`}>{fieldLabel(t, item)}</span>
      <Segmented
        mode="radio"
        fit
        labelledBy={`${id}-label`}
        value={current}
        options={options.map(o => ({ ...o, disabled: readOnly }))}
        onChange={next => {
          if (readOnly) return
          editing.current = false
          setError(null)
          onWrite(item, next === '' ? undefined : next)
        }}
        itemTestId={`${id}-`}
        testId={`${id}-choice`}
      />
      {on && (
        <div className="rt-prefill__tokens">
          <label className="dk-label rt-prefill__tokens-label" htmlFor={id}>{t('engineSettings.prefill.tokens')}</label>
          <input
            id={id}
            className="dk-input rt-field__input"
            type="text"
            inputMode="numeric"
            value={text}
            placeholder={t('engineSettings.prefill.tokensAuto')}
            readOnly={readOnly}
            aria-invalid={error ? 'true' : undefined}
            aria-describedby={error ? `${hintId} ${errorId}` : hintId}
            onChange={e => type(e.target.value)}
            onBlur={() => { editing.current = false }}
            data-testid={id}
          />
        </div>
      )}
      {error && <p className="dk-field-error" id={errorId} role="alert" data-testid={errorId}><Icon name="alert-circle" />{error}</p>}
      <div className="dk-hint rt-field__hint" id={hintId}>
        <code className="rt-flag rt-flag--hint" data-testid={`${id}-option`}>{item.option}</code>
        <MoreText text={t('engineSettings.prefill.tradeoff')} rest={t('engineSettings.fieldHints.options_prefill_budget', { defaultValue: item.doc })} testId={`${id}-tradeoff`} />
      </div>
    </div>
  )
}
