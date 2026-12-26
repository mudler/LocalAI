import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Button, Segmented, Slider, Tag } from '../../ui'
import Icon from '../../Icon'
import { namedChoice, readItem, validate } from '../../../utils/engineSettings'
import { contextLabel } from '../../../utils/placement'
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
  // A default that is words, not a value, with its own translation.
  const words = t(`engineSettings.defaultTexts.${item.id.replace(/\./g, '_')}`, { defaultValue: '' })
  if (words) return t('engineSettings.defaultIs', { value: words })
  const d = item.default
  if (d === undefined || d === null || d === '') return t('engineSettings.default')
  if (d === true || d === 'true') return t('engineSettings.defaultIs', { value: t('engineSettings.on') })
  if (d === false || d === 'false') return t('engineSettings.defaultIs', { value: t('engineSettings.off') })
  if (/\s/.test(String(d))) return t('engineSettings.default')
  return t('engineSettings.defaultIs', { value: choiceWords(t, String(d)) })
}

// The words of the unset choice of a speed patch switch, from what the loaded
// model reported. Null keeps the schema's default words.
function automaticLabel(t, patch) {
  const r = patch.report
  if (!r) return null
  if (r.kind === 'unused') return t(`engineSettings.patches.auto.${r.reason === 'mmap' ? 'unusedMmap' : 'unused'}`)
  if (r.kind === 'maximum') return t(`engineSettings.patches.auto.maximum${r.state === 'on' ? 'On' : 'Off'}`)
  if (r.kind !== 'auto') return t('engineSettings.patches.auto.plain')
  if (r.state === 'on' && r.types.length) {
    // Weight type names are codes: a comma list reads the same in every language and stays short.
    const types = r.types.join(', ')
    return t('engineSettings.patches.auto.onTypes', { types })
  }
  return t(`engineSettings.patches.auto.${r.state}${patch.gpu ? 'Gpu' : 'Hardware'}`)
}

// One engine setting: a label, the control its type asks for, the
// command-line flag and the server's description. Typed text that does not
// validate stays in the box, is marked, and is not written.
//
//   item        a setting of the schema (utils/engineSettings normalizeSchema)
//   values      the editor's flat values
//   onWrite     (item, value) => void; undefined unsets the setting
//   onValidity  (id, ok) => void
//   patch       for a speed patch switch: { report, gpu }, where report is
//               what the loaded model said (utils/engineDefaults switchReport)
//   presets     numbers offered as one-click buttons before the number box,
//               beside the Default button that unsets the setting
export default function RuntimeField({ item, annotation, presets, values, onWrite, onValidity, readOnly, patch = null, className = '' }) {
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
  // A speed patch switch shows plain words and keeps the technical ones, the
  // schema's, behind More.
  const details = patch ? t(`engineSettings.fieldDetails.${item.id.replace(/\./g, '_')}`, { defaultValue: '' }) : ''
  const hint = (
    <div className="dk-hint rt-field__hint" id={hintId}>
      {item.flag && <code className="rt-flag rt-flag--hint" data-testid={`${id}-flag`}>{item.flag}</code>}
      {item.env && <code className="rt-flag rt-flag--hint" data-testid={`${id}-env`}>{item.env}</code>}
      {patch && <code className="rt-flag rt-flag--hint" data-testid={`${id}-option`}>{item.option}</code>}
      {doc && <MoreText text={doc} rest={details} />}
      {patch && item.changesOutput && item.quality && (
        <p className="rt-field__quality" data-testid={`${id}-quality`}>
          {t(`engineSettings.speed.qualityOf.${item.option}`, { defaultValue: item.quality })}
        </p>
      )}
    </div>
  )
  // The hardware a setting changes, so nobody expects a Metal switch to do
  // anything on CUDA.
  // A switch the report places on this hardware needs no tag.
  const mmapped = patch?.report?.reason === 'mmap'
  const placed = patch?.report && (patch.report.kind !== 'unused' || mmapped)
  const hardware = item.hardware && !placed && (
    <Tag icon="cpu" title={t('engineSettings.hardware', { hardware: item.hardware })} testId={`${id}-hardware`}>
      {item.hardware}
    </Tag>
  )
  // Whether the switch keeps the text exact or can change it slightly.
  const exactness = patch && (
    <Tag tone={item.changesOutput ? 'warn' : 'neutral'} testId={`${id}-exactness`}>
      {t(`engineSettings.speed.${item.changesOutput ? 'changesOutput' : 'exact'}`)}
    </Tag>
  )
  const environment = patch?.report?.kind === 'environment' ? patch.report : null
  const automatic = patch ? automaticLabel(t, patch) : null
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
  } else if (presets) {
    const options = [
      { id: 'default', label: defaultLabel(t, item) },
      ...presets.map(n => ({ id: String(n), label: contextLabel(n) })),
    ]
    control = (
      <div className="rt-presets">
        <Segmented
          mode="radio"
          labelledBy={`${id}-label`}
          value={value === undefined ? 'default' : String(value)}
          options={options.map(o => ({ ...o, disabled: readOnly }))}
          onChange={next => {
            if (readOnly) return
            const n = next === 'default' ? undefined : Number(next)
            // Replaces whatever is in the box, a value that did not validate included.
            editing.current = false
            setError(null)
            setText(shown(n))
            onWrite(item, n)
          }}
          itemTestId={`${id}-preset-`}
          testId={`${id}-presets`}
        />
        {numberBox()}
      </div>
    )
  } else if (item.type === 'bool' || (item.type === 'enum' && item.enum.length <= 3)) {
    const options = item.type === 'bool'
      ? [{ id: '', label: automatic || defaultLabel(t, item) }, { id: 'true', label: t('engineSettings.on') }, { id: 'false', label: t('engineSettings.off') }]
      : [{ id: '', label: defaultLabel(t, item) }, ...item.enum.map(v => ({ id: v, label: choiceWords(t, v) }))]
    const current = value === undefined ? '' : String(value)
    control = (
      <Segmented
        mode="radio"
        fit
        labelledBy={`${id}-label`}
        value={current}
        options={options.map(o => ({ ...o, disabled: readOnly || Boolean(environment) }))}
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
    <div className={`dk-field rt-field ${className}`.trim()} data-testid={`${id}-field`}>
      {hardware || exactness
        ? (
          <div className="rt-field__head">
            {grouped
              ? <span className="dk-label" id={`${id}-label`}>{label}</span>
              : <label className="dk-label" id={`${id}-label`} htmlFor={id}>{label}</label>}
            {exactness}
            {hardware}
          </div>
        )
        : grouped
          ? <span className="dk-label" id={`${id}-label`}>{label}</span>
          : <label className="dk-label" id={`${id}-label`} htmlFor={id}>{label}</label>}
      {control}
      {annotation}
      {environment && (
        <p className="rt-override rt-override--note" data-testid={`${id}-environment`}>
          <Icon name="lock" />
          <span>{t(`engineSettings.patches.environment.${environment.state}`, { env: item.env })}</span>
        </p>
      )}
      {mmapped && (
        <p className="rt-override rt-override--note" data-testid={`${id}-mmap`}>
          <Icon name="info" />
          <span>{t('engineSettings.patches.mmapNote')}</span>
        </p>
      )}
      {patch && value !== undefined && (
        <p className="rt-override" data-testid={`${id}-override`}>
          {!environment && <span>{t(`engineSettings.patches.override.${value ? 'on' : 'off'}`)}</span>}
          {!readOnly && (
            <Button size="sm" variant="ghost" icon="undo" onClick={() => onWrite(item, undefined)} data-testid={`${id}-automatic`}>
              {t('engineSettings.patches.backToAutomatic')}
            </Button>
          )}
        </p>
      )}
      {error && <p className="dk-field-error" id={errorId} role="alert" data-testid={`${id}-error`}><Icon name="alert-circle" />{error}</p>}
      {hint}
    </div>
  )
}
