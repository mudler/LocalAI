/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../../Dialog'
import Icon from '../../Icon'
import { Button, EmptyState, StatusChip, Tag } from '../../ui'
import { MAX_CONNECTIONS, bindingNote } from '../../../addons/delegationCalls'
import { bindingName, destinationFields, hasDestinations, keyWords, missingDefaults, sendsByDefault, storedConnections } from '../../../addons/delegationModel'
import { CONNECTIONS_PATH } from '../../../utils/connectionsTabs'
import DestinationFields from './DestinationFields'
import ResourceNote from './ResourceNote'
import { bindingOf, destinationWords, list, titleOf } from './words'

export const NEW_CONNECTION = `${CONNECTIONS_PATH}?tab=messaging`
// The line that says what the Default chip of a connection means.
const DEFAULT_NOTE = 'ao-setup-default-connections'

// Where the add-on may reach the person: their own connections, each with what
// it is for when the add-on says what its messages are for. An add-on that
// does not has one connection. What no connection takes goes to LocalAI
// notifications, when the person agrees.
export default function ConnectionsSection({ setup, inbox, places }) {
  const { t, i18n } = useTranslation('addons')
  // The connection being edited, '' for a new one, null while closed.
  const [editing, setEditing] = useState(null)
  const { view, draft, busy } = setup
  const bindings = view.bindings || []
  const purposes = view.purposes || []
  const several = purposes.length > 0
  const chosen = draft.connections
  const missing = missingDefaults(view, chosen)
  const free = bindings.filter(b => !b.unavailable && !chosen.some(c => c.binding === b.id))
  const canAdd = several ? free.length > 0 && chosen.length < MAX_CONNECTIONS : bindings.length > 0
  const set = (connections) => setup.edit({ connections })
  // With places, default delivery is an advanced matter. It starts open only for
  // a person who already has a default connection that delivers.
  const [advanced, setAdvanced] = useState(() => storedConnections(view).some(c => c.default !== false))
  // With a place picker, the connections are about default delivery; channels
  // are places. A person with places but no connection row is reachable.
  const hasPlaces = Boolean(places?.data?.grants.length)
  const apply = (previous, next) => {
    if (!several) set([next])
    else if (previous) set(chosen.map(c => (c.binding === previous ? next : c)))
    else set([...chosen, next])
    setEditing(null)
  }

  const shared = view.asks?.includes('connector.notify') && <ResourceNote resource={view.resource} plain="connections.sharedDefault" named="connections.sharedDefaultNoun" id={DEFAULT_NOTE} testId="delegation-connections-default" />
  const add = canAdd && (
    <Button size="sm" icon={!several && chosen.length ? 'swap' : 'plus'} disabled={busy} onClick={() => setEditing('')} data-testid="delegation-binding">
      {t(!several && chosen.length ? 'setup.connection.change' : 'connections.add')}
    </Button>
  )

  const body = (
    <>
      {places
        ? (
          <header className="ao-box__head">
            <div>{shared}</div>
            {add}
          </header>
        )
        : (
          <header className="ao-box__head">
            <div>
              <h3 id="ao-setup-connections" className="ao-box__title">{t('setup.connection.title')}</h3>
              <p className="ao-note">{t(setup.asks.reminderConnection ? 'connections.noteReminders' : several ? 'connections.note' : 'connections.noteOne')}</p>
              {shared}
            </div>
            {add}
          </header>
        )}
      {!places && bindings.length === 0 && chosen.length === 0 && (
        <EmptyState
          variant="unavailable"
          title={t('setup.connection.noneTitle')}
          body={t(setup.asks.reminderConnection ? 'setup.connection.noneBodyReminders' : 'setup.connection.noneBody')}
          actions={<Button size="sm" icon="plus" to={NEW_CONNECTION}>{t('setup.connection.new')}</Button>}
        />
      )}
      {bindings.length > 0 && chosen.length === 0 && !hasPlaces && <p className="ao-note">{t(setup.asks.reminderConnection ? 'setup.connection.notChosenReminders' : 'setup.connection.notChosen')}</p>}
      <ul className="ao-rows">
        {chosen.map(c => {
          const b = bindingOf(view, c.binding)
          const note = bindingNote(b)
          const name = bindingName(b) || t('setup.connection.gone')
          return (
            <li key={c.binding} className="ao-row ao-row--connection" data-testid="delegation-connection" data-binding={c.binding}>
              <span className="ao-avatar ao-avatar--square" aria-hidden="true"><Icon name="send" /></span>
              <span className="ao-row__text">
                <span className="ao-row__name">
                  {name}
                  {b && <StatusChip tone={b.enabled ? 'ok' : 'warn'} label={t(b.enabled ? 'setup.on' : 'setup.off')} />}
                  {sendsByDefault(view, c) && <Tag testId="default-chip" aria-describedby={DEFAULT_NOTE}>{t('setup.defaultChip')}</Tag>}
                </span>
                {several && (
                  <span className="ao-agent__chips" data-testid="delegation-connection-purposes">
                    {c.purposes.length
                      ? c.purposes.map(id => <Tag key={id}>{titleOf(purposes, id, i18n.language)}</Tag>)
                      : c.every
                        ? <Tag>{t('connections.everything')}</Tag>
                        : <Tag tone="warn">{t('connections.nothing')}</Tag>}
                  </span>
                )}
                {b && <span className="ao-note">{b.buttons ? t('connections.buttons', { kind: b.kind }) : b.kind}</span>}
                {hasDestinations(view) && <span className="ao-note">{destinationWords(b, c, t, i18n.language)}</span>}
                {b?.notifyUsing && !note && !hasDestinations(view) && (
                  <span className="ao-note" data-testid="delegation-notify-using">
                    {t(`setup.notify.using.${b.notifyUsing.source === 'paired' ? 'paired' : 'allowed'}`, { chat: b.notifyUsing.chat })}
                  </span>
                )}
                {note && !(note === 'noChat' && c.default === false) && <span className="ao-warn-text ao-note" data-testid="delegation-binding-note">{t(`delegation.note.${note}`)}</span>}
              </span>
              {several && <Button size="sm" variant="ghost" disabled={busy} onClick={() => setEditing(c.binding)} aria-label={t('connections.editNamed', { name })} data-testid="delegation-edit-connection">{t('connections.edit')}</Button>}
              <Button size="sm" variant="ghost" icon="close" disabled={busy} onClick={() => set(chosen.filter(x => x.binding !== c.binding))} aria-label={t('setup.connection.remove', { name })} data-testid="delegation-remove-connection" />
            </li>
          )
        })}
      </ul>
      {chosen.length > 0 && missing.length > 0 && !draft.inbox && (
        <p className="ao-note ao-warn-text">{t('connections.missing', { purposes: list(missing.map(p => keyWords(p, 'title', i18n.language)), i18n.language) })}</p>
      )}
      {inbox}
      {editing !== null && (
        <ConnectionDialog
          view={view}
          current={editing ? chosen.find(c => c.binding === editing) : several ? null : chosen[0] || null}
          taken={several ? chosen.map(c => c.binding).filter(id => id !== editing) : []}
          onClose={() => setEditing(null)}
          onApply={(next) => apply(editing, next)}
          places={places}
        />
      )}
    </>
  )
  if (!places) return <section className="ao-box" aria-labelledby="ao-setup-connections" id="ao-section-connections">{body}</section>
  return (
    <details className="ao-box ao-advanced" id="ao-section-connections" data-testid="advanced" open={advanced} onToggle={(e) => setAdvanced(e.currentTarget.open)}>
      <summary>
        <h3 className="ao-box__title">{t('places.defaults.title')}</h3>
        <span className="ao-note ao-block">{t('places.defaults.note')}</span>
      </summary>
      <div>{body}</div>
    </details>
  )
}

// Which connection, and what it is for. For a new one nothing is ticked: the
// person says what goes there.
function ConnectionDialog({ view, current, taken, onApply, onClose, places }) {
  const { t, i18n } = useTranslation('addons')
  const purposes = view.purposes || []
  const [binding, setBinding] = useState(current?.binding || '')
  const [grant, setGrant] = useState(() => destinationFields(view, current))
  const selected = bindingOf(view, binding)
  const [chosen, setChosen] = useState(() => (current ? (current.every ? purposes.map(p => p.id) : current.purposes) : []))
  const options = (view.bindings || []).filter(b => !taken.includes(b.id))
  const description = b => {
    const note = bindingNote(b)
    if (!note || (note === 'noChat' && hasDestinations(view))) return b.kind
    return [b.kind, t(`delegation.note.${note}`)].join(' · ')
  }
  const ready = selected && !selected.unavailable && (!purposes.length || chosen.length > 0)
  return (
    <Dialog
      title={t(current && purposes.length ? 'connections.editTitle' : 'connections.add')}
      onClose={onClose}
      closeLabel={t('catalog.close')}
      testId="connection-picker"
      className="ao-connection-picker"
      foot={(
        <>
          <Button variant="ghost" onClick={onClose}>{t('catalog.cancel')}</Button>
          <Button variant="primary" disabled={!ready} onClick={() => onApply({ binding, ...grant, purposes: purposes.map(p => p.id).filter(id => chosen.includes(id)) })} data-testid="connection-picker-add">{t(current ? 'connections.use' : 'connections.addIt')}</Button>
        </>
      )}
    >
      <fieldset className="ao-choices">
        <legend>{t('setup.connection.which')}</legend>
        {options.map(b => (
          <label key={b.id} className="dk-choice ao-choice">
            <input type="radio" className="dk-radio" name="connection" value={b.id} checked={binding === b.id} disabled={b.unavailable} onChange={() => {
              setBinding(b.id)
              setGrant(destinationFields(view, current?.binding === b.id ? current : null))
            }} />
            <span className="ao-row__text">
              <span className="ao-row__name">{bindingName(b)}</span>
              <span className="ao-note">{description(b)}</span>
            </span>
          </label>
        ))}
      </fieldset>
      <Button size="sm" variant="ghost" icon="plus" to={NEW_CONNECTION}>{t('setup.connection.new')}</Button>
      {purposes.length > 0 && (
        <fieldset className="ao-choices" data-testid="connection-purposes">
          <legend>{t('connections.whatFor')}</legend>
          {purposes.map(p => (
            <label key={p.id} className="dk-choice ao-choice">
              <input type="checkbox" className="dk-check" checked={chosen.includes(p.id)} onChange={(e) => setChosen(list => (e.target.checked ? [...list, p.id] : list.filter(x => x !== p.id)))} data-testid={`connection-purpose-${p.id}`} />
              <span className="ao-row__text">
                <span className="ao-row__name">{keyWords(p, 'title', i18n.language)}</span>
                {p.description && <span className="ao-note">{keyWords(p, 'description', i18n.language)}</span>}
              </span>
            </label>
          ))}
          <p className="ao-note">{t('connections.fromAddon')}</p>
        </fieldset>
      )}
      {hasDestinations(view) && selected && !selected.unavailable && (
        <DestinationFields binding={selected} grant={grant} places={places} onChange={patch => setGrant({ ...grant, ...patch })} />
      )}
    </Dialog>
  )
}
