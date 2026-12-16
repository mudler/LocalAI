// eslint-disable-next-line no-unused-vars
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
// eslint-disable-next-line no-unused-vars
import ModelPicker from '../ModelPicker'
// eslint-disable-next-line no-unused-vars
import { Callout, ListPicker, Segmented } from '../ui'
// eslint-disable-next-line no-unused-vars
import PickedChips from '../ui/PickedChips'

// "All" or "Only these" for one kind of resource of a user. The picks are the
// caller's and stay while the mode changes, so nothing is lost before Save.
//   kind     'addons' | 'models' (names the strings)
//   only     true: the user has only the picks
//   off      why the choice cannot be made now; the mode control is disabled
function AccessMode({ kind, name, only, onOnly, count, off, children }) {
  const { t } = useTranslation('admin')
  const key = `users.sheet.${kind}`
  return (
    <section className="us-section us-pick" aria-label={t(`${key}.access`)} data-testid={`access-${kind}`}>
      <p className="us-eyebrow">{t(`${key}.title`)}</p>
      <Segmented
        mode="radio" label={t(`${key}.access`)} value={only ? 'only' : 'all'}
        onChange={id => onOnly(id === 'only')} className="us-pick__mode"
        options={[
          { id: 'all', label: t(`${key}.all`), disabled: !!off },
          { id: 'only', label: t(`${key}.only`), disabled: !!off },
        ]}
      />
      {off ? <p className="us-hint us-pick__hint">{off}</p> : (
        <>
          <p className="us-hint us-pick__hint">{t(`${key}.${only ? 'onlyHint' : 'allHint'}`)}</p>
          {only && count === 0 && <p className="us-pick__empty" role="status">{t(`${key}.empty`, { name })}</p>}
          {only && children}
        </>
      )}
    </section>
  )
}

function glyph(title) {
  return (title || '?').trim().charAt(0).toUpperCase() || '?'
}

//   installed     [{ id, title, description }]
//   unavailable   the server could not read what is installed: the picks are
//                 kept and shown by id, and none is called "Not installed"
export function AddonAccess({ name, value, onChange, installed, unavailable, off }) {
  const { t } = useTranslation('admin')
  const picks = value.addons || []
  const byId = useMemo(() => new Map((installed || []).map(a => [a.id, a])), [installed])
  const items = useMemo(() => (installed || []).map(a => ({ id: a.id, label: a.title || a.id, description: a.description })), [installed])
  const setPicks = addons => onChange({ ...value, addons })
  const chips = picks.map((id) => {
    const found = byId.get(id)
    const label = found ? (found.title || id) : id
    return { id, label, icon: glyph(found || unavailable ? label : '?'), missing: !found && !unavailable }
  })
  return (
    <AccessMode kind="addons" name={name} only={!!value.enabled} onOnly={enabled => onChange({ ...value, enabled })} count={picks.length} off={off}>
      <PickedChips items={chips} label={t('users.sheet.addons.selected')} onRemove={id => setPicks(picks.filter(p => p !== id))} />
      {unavailable ? (
        <Callout tone="warn" testId="access-addons-unavailable">{t('users.sheet.addons.unavailable')}</Callout>
      ) : items.length === 0 ? (
        <p className="us-hint">{t('users.sheet.addons.none')}</p>
      ) : (
        <ListPicker
          multiple filter variant="field" items={items} value={picks} onChange={setPicks}
          ariaLabel={t('users.sheet.addons.add')} label={t('users.sheet.addons.title')}
          filterLabel={t('users.sheet.addons.search')} noMatchText={t('users.sheet.addons.noMatch')}
          testId="access-addon-picker"
          triggerContent={(
            <>
              <Icon name="plus" />
              <span className="home-chip__text">{t('users.sheet.addons.add')}</span>
              {picks.length > 0 && <span className="home-chip__count">{picks.length}</span>}
            </>
          )}
          renderRow={(row, { selected }) => (
            <>
              <span className="home-pick__glyph" aria-hidden="true">{glyph(row.label)}</span>
              <span className="home-menu__main">
                <span className="home-menu__label">{row.label}</span>
                {row.description && <span className="home-menu__desc us-pick__desc">{row.description}</span>}
              </span>
              {selected && <Icon name="check" className="home-menu__check" />}
            </>
          )}
        />
      )}
    </AccessMode>
  )
}

//   names   the installed models, or undefined when the server did not say
export function ModelAccess({ name, value, onChange, names }) {
  const { t } = useTranslation('admin')
  const picks = value.models || []
  const models = useMemo(() => (names || []).map(id => ({ id })), [names])
  const add = t('users.sheet.models.add')
  return (
    <AccessMode kind="models" name={name} only={!!value.enabled} onOnly={enabled => onChange({ ...value, enabled })} count={picks.length}>
      <ModelPicker
        multiple variant="field" searchable models={models} value={picks}
        onChange={next => onChange({ ...value, models: next })}
        showWarm={false} rememberSelection={false} autoSelect={false}
        icon="plus" showCount markMissing={models.length > 0} placeholder={add}
        labels={{ label: add, title: add, chips: t('users.sheet.models.selected'), search: t('users.sheet.models.search'), noMatch: t('users.sheet.models.noMatch') }}
      />
      {names && names.length === 0 && <p className="us-hint">{t('users.sheet.models.none')}</p>}
    </AccessMode>
  )
}
