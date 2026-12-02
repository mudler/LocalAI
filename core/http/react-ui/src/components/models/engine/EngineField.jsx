import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Segmented, Slider, Tag } from '../../ui'
import Icon from '../../Icon'
import { namedChoice, readItem, validate } from '../../../utils/engineSettings'
import { choiceWords, fieldLabel } from './labels'
// eslint-disable-next-line no-unused-vars
import MoreText from './MoreText'

const shown = (v) => (v === undefined || v === null ? '' : String(v))

// The "Default" choice of a setting, with the server's default when it is a
// value ("auto", "f16", "1"). A default the server describes in words
// ("backend default") is English prose and is left to the hint.
function defaultLabel(t, item) {
  // A caller that has the default in translated words (a default that
  // depends on other settings) passes it as defaultText.
  if (item.defaultText) return t('engineSettings.defaultIs', { value: item.defaultText })
  const d = item.default
  if (d === undefined || d === null || d === '') return t('engineSettings.default')
  if (d === true || d === 'true') return t('engineSettings.defaultIs', { value: t('engineSettings.on') })
  if (d === false || d === 'false') return t('engineSettings.defaultIs', { value: t('engineSettings.off') })
  if (/\s/.test(String(d))) return t('engineSettings.default')
  return t('engineSettings.defaultIs', { value: choiceWords(t, String(d)) })
}

// One engine setting: a label, the control its type asks for, the
// command-line flag and the server's description. Typed text that does not
// validate stays in the box, is marked, and is not written.
//
//   item        a setting of the schema (utils/engineSettings normalizeSchema)
//   values      the editor's flat values
//   onWrite     (item, value) => void; undefined unsets the setting
//   onValidity  (id, ok) => void
export default function RuntimeField({ item, values, onWrite, onValidity, readOnly }) {
  const { t } = useTranslation('modelEditor')
  const value = readItem(values, item)
  const id = `rt-${item.id.replace(/\./g, '-')}`
  const label = fieldLabel(t, item)

  // A setting with named values shows a number in the box only when it holds one.
  const named = namedChoice(item, value)
  const boxValue = named === undefined ? value : undefined
  const [text, setText] = useState(shown(boxValue))
  const [error, setError] = useState(null)
  // The fixed choice of a setting with named values, picked before a number is typed.
  const [fixed, setFixed] = useState(false)
  const editing = useRef(false)
  useEffect(() => {
    if (!editing.current) { setText(shown(boxValue)); setError(null) }
  }, [boxValue])
  useEffect(() => { onValidity?.(item.id, !error) }, [error, item.id, onValidity])
  useEffect(() => () => onValidity?.(item.id, true), [item.id, onValidity])

  const type = (next) => {
    editing.current = true
    setText(next)
    const got = validate(item, next)
    if (got.ok) {
      setError(null)
      onWrite(item, got.value)
    } else {
      setError(t(`engineSettings.errors.${got.error}`, got.params || {}))
    }
  }
  const settle = () => {
    editing.current = false
    const now = readItem(values, item)
    if (!error) setText(shown(namedChoice(item, now) === undefined ? now : undefined))
  }

  const hintId = `${id}-hint`
  const errorId = `${id}-error`
  // A translated hint when there is one; else the server's words.
  const doc = item.doc ? t(`engineSettings.fieldHints.${item.id.replace(/\./g, '_')}`, { defaultValue: item.doc }) : ''
  const hint = (
    <div className="dk-hint rt-field__hint" id={hintId}>
      {item.flag && <code className="rt-flag rt-flag--hint" data-testid={`${id}-flag`}>{item.flag}</code>}
      {item.env && <code className="rt-flag rt-flag--hint" data-testid={`${id}-env`}>{item.env}</code>}
      {doc && <MoreText text={doc} />}
    </div>
  )
  // The hardware a setting changes, so nobody expects a Metal switch to do
  // anything on CUDA.
  const hardware = item.hardware && (
    <Tag icon="cpu" title={t('engineSettings.hardware', { hardware: item.hardware })} testId={`${id}-hardware`}>
      {item.hardware}
    </Tag>
  )
  const describedBy = error ? `${hintId} ${errorId}` : hintId

  const numberBox = (extra = {}) => (
    <input
      id={id}
      className={`dk-input rt-field__input`}
      type="text"
      inputMode={item.type === 'float' ? 'decimal' : 'numeric'}
      value={text}
      placeholder={defaultLabel(t, item)}
      readOnly={readOnly}
      aria-invalid={error ? 'true' : undefined}
      aria-describedby={describedBy}
      onChange={e => type(e.target.value)}
      onBlur={settle}
      data-testid={id}
      {...extra}
    />
  )

  let control
  if (item.named) {
    // Default, each named value (auto, off), or a fixed number typed in the box.
    const current = value === undefined && !fixed ? '' : (named !== undefined && !fixed ? named : 'fixed')
    const options = [
      { id: '', label: defaultLabel(t, item) },
      ...item.named.map(n => ({ id: n.value, label: choiceWords(t, n.word) })),
      { id: 'fixed', label: t('engineSettings.fixed') },
    ]
    control = (
      <>
        <Segmented
          mode="radio"
          labelledBy={`${id}-label`}
          value={current}
          options={options.map(o => ({ ...o, disabled: readOnly }))}
          onChange={next => {
            if (readOnly) return
            if (next === 'fixed') { setFixed(true); return }
            setFixed(false); setError(null)
            onWrite(item, next === '' ? undefined : next)
          }}
          itemTestId={`${id}-`}
          testId={`${id}-choice`}
        />
        {current === 'fixed' && numberBox({ 'aria-labelledby': `${id}-label` })}
      </>
    )
  } else if (item.type === 'bool' || (item.type === 'enum' && item.enum.length <= 3)) {
    const options = item.type === 'bool'
      ? [{ id: '', label: defaultLabel(t, item) }, { id: 'true', label: t('engineSettings.on') }, { id: 'false', label: t('engineSettings.off') }]
      : [{ id: '', label: defaultLabel(t, item) }, ...item.enum.map(v => ({ id: v, label: choiceWords(t, v) }))]
    const current = value === undefined ? '' : String(value)
    control = (
      <Segmented
        mode="radio"
        labelledBy={`${id}-label`}
        value={current}
        options={options.map(o => ({ ...o, disabled: readOnly }))}
        onChange={next => {
          if (readOnly) return
          onWrite(item, next === '' ? undefined : item.type === 'bool' ? next === 'true' : next)
        }}
        itemTestId={`${id}-`}
        testId={id}
      />
    )
  } else if (item.type === 'enum') {
    control = (
      <span className="dk-select-wrap">
        <select
          id={id}
          className="dk-select"
          value={value === undefined ? '' : String(value)}
          disabled={readOnly}
          aria-describedby={hintId}
          onChange={e => onWrite(item, e.target.value === '' ? undefined : e.target.value)}
          data-testid={id}
        >
          <option value="">{defaultLabel(t, item)}</option>
          {item.enum.map(v => <option key={v} value={v}>{v}</option>)}
        </select>
      </span>
    )
  } else if (item.type === 'float' && item.min !== undefined && item.max !== undefined) {
    control = (
      <Slider
        id={id}
        range={{ min: item.min, max: item.max, step: item.max - item.min > 1 ? 0.05 : 0.01 }}
        value={text}
        onChange={next => { type(next); editing.current = false }}
        label={label}
        placeholder={defaultLabel(t, item)}
        resetLabel={t('engineSettings.reset', { name: label })}
        invalid={Boolean(error)}
        describedBy={describedBy}
        disabled={readOnly}
        testId={id}
      />
    )
  } else {
    control = (
      <input
        id={id}
        className={`dk-input${item.type === 'string' ? ' dk-input--mono' : ''} rt-field__input`}
        type="text"
        inputMode={item.type === 'int' ? 'numeric' : item.type === 'float' ? 'decimal' : undefined}
        value={text}
        placeholder={defaultLabel(t, item)}
        readOnly={readOnly}
        aria-invalid={error ? 'true' : undefined}
        aria-describedby={describedBy}
        onChange={e => type(e.target.value)}
        onBlur={settle}
        data-testid={id}
      />
    )
  }

  // A radio group is named by aria-labelledby; a label element would point at nothing.
  const grouped = Boolean(item.named) || item.type === 'bool' || (item.type === 'enum' && item.enum.length <= 3)
  return (
    <div className="dk-field rt-field" data-testid={`${id}-field`}>
      {hardware
        ? (
          <div className="rt-field__head">
            {grouped
              ? <span className="dk-label" id={`${id}-label`}>{label}</span>
              : <label className="dk-label" id={`${id}-label`} htmlFor={id}>{label}</label>}
            {hardware}
          </div>
        )
        : grouped
          ? <span className="dk-label" id={`${id}-label`}>{label}</span>
          : <label className="dk-label" id={`${id}-label`} htmlFor={id}>{label}</label>}
      {control}
      {error && <p className="dk-field-error" id={errorId} role="alert" data-testid={`${id}-error`}><Icon name="alert-circle" />{error}</p>}
      {hint}
    </div>
  )
}
