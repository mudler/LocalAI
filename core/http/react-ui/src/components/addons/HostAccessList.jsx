/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import HostOpRow, { OpGroup } from './HostOpRow'
import { familyName, groupOps, tickable } from './hostGrantsState'

// The words under one operation: why its switch cannot move, or what leaving
// it off means. The owner decides every status; this only says it.
export function opNote(op, t) {
  if (op.status === 'blocked') return { reason: t('hostAccess.op.blocked') }
  if (op.status === 'unsupported') return { reason: t('hostAccess.op.unsupported') }
  if (op.status === 'allowed') return { reason: t(op.source === 'deployment' ? 'hostAccess.op.byDeployment' : 'hostAccess.op.alreadyAllowed') }
  return { desc: t(op.required ? 'hostAccess.op.required' : 'hostAccess.op.optional') }
}

// The operations an add-on asks for, in groups, one switch each. Required ones
// are on and cannot be turned off; optional ones start off. A blocked one is
// greyed with the reason. `added` highlights what a new version asks for on
// top of what the old one held.
export default function HostAccessList({ ops, ticked, onTick, added = [], testId = 'hostaccess', locked = false }) {
  const { t } = useTranslation('addons')
  return (
    <div className="ha-list" data-testid={`${testId}-list`}>
      {groupOps(ops).map(g => (
        <OpGroup key={g.family} title={t(`hostAccess.family.${g.family}`, { defaultValue: familyName(g.family) })} testId={`${testId}-group-${g.family}`}>
          {g.ops.map(op => {
            const on = tickable(op) ? ticked.includes(op.name) : op.status === 'allowed'
            const note = opNote(op, t)
            const isNew = added.includes(op.name)
            return (
              <HostOpRow
                key={op.name}
                name={op.title}
                blurb={op.text}
                desc={note.desc}
                reason={note.reason}
                risk={op.risk ? t(`hostAccess.risk.${op.risk}`) : ''}
                isNew={isNew}
                newLabel={t('hostAccess.op.new')}
                checked={on}
                disabled={locked || !tickable(op) || op.required}
                onChange={(next) => onTick(op.name, next)}
                testId={`${testId}-op`}
                data={{ op: op.name, required: op.required ? 'true' : 'false', status: op.status, added: isNew ? 'true' : undefined }}
              />
            )
          })}
        </OpGroup>
      ))}
    </div>
  )
}

// The operations the add-on declares that this deployment cannot run. They are
// not offered for approval; the owner decides which they are and why.
export function UnavailableOps({ items, testId = 'hostaccess' }) {
  const { t } = useTranslation('addons')
  if (!items || items.length === 0) return null
  return (
    <div className="ao-unavailable" data-testid={`${testId}-unavailable`}>
      <h4 className="ao-unavailable__title">{t('hostAccess.unavailable.title')}</h4>
      <p className="ao-quiet">{t('hostAccess.unavailable.intro')}</p>
      <ul>
        {items.map(u => (
          <li key={u.op} data-testid={`${testId}-unavailable-op`} data-op={u.op} data-required={u.required ? 'true' : 'false'}>
            <code>{u.op}</code>
            {u.required ? ` (${t('hostAccess.unavailable.required')})` : ''}
            {u.reason ? ` - ${u.reason}` : ''}
          </li>
        ))}
      </ul>
    </div>
  )
}
