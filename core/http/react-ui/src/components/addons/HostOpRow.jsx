/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import Icon from '../Icon'
import { Switch, Tag } from '../ui'
import './host-access.css'

// One operation of the Host access screens: the same row in the add-on card,
// the install step and the approval dialog. The name and a risk tag come
// first, then one sentence of what it does, then one line of state (why the
// switch cannot move, or what leaving it off means), then where the grant
// came from. The switch is on the right and a click on the name toggles it.
//
//   name, blurb   the operation's title and its sentence
//   risk          the words of its risk tag ("Network"); nothing when empty
//   desc          what leaving it off means, or the stale note
//   reason        why the switch is disabled; drawn with an info icon
//   by            who granted it and when, under the sentence
//   byKind        deployment | you | blanket: blanket is drawn as a warning
//   isNew         the operation is new in this version
//   newLabel      the words of the "new" tag
//   data          data-* attributes of the row
export default function HostOpRow({ name, blurb, risk, desc, reason, by, byKind, isNew = false, newLabel, checked, disabled = false, onChange, testId, data = {} }) {
  const nameId = useId()
  const descId = useId()
  const switchId = useId()
  const line = reason || desc
  const attrs = Object.fromEntries(Object.entries(data).filter(([, v]) => v !== undefined).map(([k, v]) => [`data-${k}`, v]))
  return (
    <div className="ha-op" data-on={checked ? 'true' : 'false'} data-disabled={disabled ? 'true' : undefined} data-new={isNew ? 'true' : undefined} data-testid={testId} {...attrs}>
      <div className="ha-op__main">
        <div className="ha-op__head">
          <label className="ha-op__name" id={nameId} htmlFor={switchId}>{name}</label>
          {risk && <Tag>{risk}</Tag>}
          {isNew && <Tag tone="warn">{newLabel}</Tag>}
        </div>
        {blurb && <p className="ha-op__blurb">{blurb}</p>}
        {line && (
          <p className="ha-op__state" id={descId}>
            {reason && <Icon name="info" className="ha-op__why" aria-hidden="true" />}
            {line}
          </p>
        )}
        {reason && desc && <p className="ha-op__state">{desc}</p>}
        {by && <p className="ha-op__by" data-kind={byKind || undefined}>{by}</p>}
      </div>
      <Switch id={switchId} checked={checked} disabled={disabled} labelledBy={nameId} describedBy={line ? descId : undefined} onChange={onChange} />
    </div>
  )
}

// A titled group of rows: a quiet heading, the rows under it, hairlines
// between. Unknown families print their key with a capital.
export function OpGroup({ title, testId, children }) {
  const id = useId()
  return (
    <section className="ha-group" aria-labelledby={id} data-testid={testId}>
      <h4 className="ha-group__title" id={id}>{title}</h4>
      <div className="ha-group__rows">{children}</div>
    </section>
  )
}
