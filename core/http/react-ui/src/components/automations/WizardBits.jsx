/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { copyToClipboard } from '../../utils/clipboard'
import Icon from '../Icon'
import { Button } from '../ui'

// The numbered sections and the choice cards of the wizard, shared with the
// start of the editor.

export function Section({ n, title, children, testId }) {
  return (
    <section className="au-section" data-testid={testId}>
      <h2 className="au-section__h"><i className="au-section__n" aria-hidden="true">{n}</i>{title}</h2>
      {children}
    </section>
  )
}

export function Choices({ name, value, onChange, options, compact = false }) {
  return (
    <div className={`au-kinds${compact ? ' au-kinds--compact' : ''}`} role="radiogroup" aria-label={name}>
      {options.map((o) => (
        <label key={o.id} className="au-kind" data-on={value === o.id || undefined} data-off={o.disabled || undefined} data-testid={`au-choice-${o.id}`}>
          <input type="radio" name={name} checked={value === o.id} disabled={o.disabled} onChange={() => onChange(o.id)} />
          {o.icon && <Icon name={o.icon} />}
          <span><b>{o.title}</b><small>{o.text}</small></span>
        </label>
      ))}
    </div>
  )
}

// One line of text with its own Copy button.
export function CopyRow({ label, value, testId }) {
  const { t } = useTranslation('chats')
  const [copied, setCopied] = useState(false)
  return (
    <div className="dk-field" data-testid={testId}>
      <span className="dk-label">{label}</span>
      <div className="au-copy">
        <input className="dk-input dk-input--mono" readOnly value={value} aria-label={label} />
        <Button icon={copied ? 'check' : 'copy'} onClick={async () => { if (await copyToClipboard(value)) setCopied(true) }}>
          {copied ? t('event.hook.copied') : t('event.hook.copy')}
        </Button>
      </div>
    </div>
  )
}

// A group of the Advanced settings: a heading in plain words and a line that
// says what the group is for.
export function Group({ title, hint, children, testId }) {
  return (
    <fieldset className="au-group" data-testid={testId}>
      <legend className="au-group__h">{title}</legend>
      {hint && <p className="dk-hint au-group__hint">{hint}</p>}
      <div className="aj-form">{children}</div>
    </fieldset>
  )
}
