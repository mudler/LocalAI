import { useEffect, useRef, useState } from 'react'
import { MAX_SLOTS, validateSlots } from '../../../utils/engineSettings'

// The number box of the Custom choice of the streams row: how many slots to
// serve. A valid number is written on Enter or when the box loses focus;
// Escape puts back the number the file holds. A text that is no number from
// 1 to MAX_SLOTS says so in plain words and is never changed to fit. While a
// valid number is typed, onDraft tells the caller (after a short wait) so it
// can ask for the memory estimate of that value.
//
//   value       the slots the file holds, or undefined
//   onCommit    (n) => void
//   onDraft     (n | null) => void; the valid number typed and not yet written
//   change      the memory change words of the typed number, or ''
export default function CustomSlots({ t, value, onCommit, onDraft, readOnly, change = '' }) {
  const [text, setText] = useState(value === undefined ? '' : String(value))
  const [error, setError] = useState('')
  const typing = useRef(false)
  const timer = useRef(null)

  // The file changed (a choice, an undo): show its number.
  useEffect(() => {
    if (!typing.current) { setText(value === undefined ? '' : String(value)); setError('') }
  }, [value])
  useEffect(() => () => clearTimeout(timer.current), [])

  const draft = (n) => {
    clearTimeout(timer.current)
    timer.current = setTimeout(() => onDraft?.(n), n === null ? 0 : 400)
  }

  const type = (next) => {
    typing.current = true
    setText(next)
    const got = validateSlots(next)
    setError(got.ok || next.trim() === '' ? '' : got.error)
    draft(got.ok && got.value !== value ? got.value : null)
  }

  const commit = () => {
    const got = validateSlots(text)
    if (!got.ok) { setError(got.error); return }
    typing.current = false
    draft(null)
    if (got.value !== value) onCommit(got.value)
    else setText(String(got.value))
  }

  const revert = () => {
    typing.current = false
    setText(value === undefined ? '' : String(value))
    setError('')
    draft(null)
  }

  return (
    <div className="rt-slots" data-testid="rt-slots">
      <label className="dk-label rt-slots__label" htmlFor="rt-slots-input">{t('engineSettings.quick.slots.label')}</label>
      <input
        id="rt-slots-input"
        className="dk-input rt-slots__input"
        type="text"
        inputMode="numeric"
        autoComplete="off"
        value={text}
        readOnly={readOnly}
        placeholder={t('engineSettings.quick.slots.placeholder')}
        aria-invalid={error ? 'true' : undefined}
        aria-describedby={error ? 'rt-slots-error' : 'rt-slots-hint'}
        onChange={e => type(e.target.value)}
        onBlur={() => { if (typing.current) commit() }}
        onKeyDown={e => {
          if (e.key === 'Enter') { e.preventDefault(); commit() }
          if (e.key === 'Escape') { e.preventDefault(); revert() }
        }}
        data-testid="rt-slots-input"
      />
      {error
        ? <p className="dk-field-error rt-slots__msg" id="rt-slots-error" role="alert" data-testid="rt-slots-error">{t(`engineSettings.quick.slots.errors.${error}`, { max: MAX_SLOTS })}</p>
        : (
          <p className="dk-hint rt-slots__msg" id="rt-slots-hint" data-testid="rt-slots-hint">
            {change || t('engineSettings.quick.slots.hint', { max: MAX_SLOTS })}
          </p>
        )}
    </div>
  )
}
