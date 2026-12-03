/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'

// Which changes of an add-on start the automation. A reminder takes several,
// or none for all. An agent or a workflow takes one: the add-on is checked
// for one change at a time. Changes that an add-on sends by itself can also
// be left open ("every change").
export default function EventTypeFields({ events, types, single, onChange }) {
  const { t } = useTranslation('chats')
  const toggle = (type) => onChange(types.includes(type) ? types.filter((x) => x !== type) : [...types, type])
  const any = !events.some((e) => e.detect === 'watch')
  return (
    <fieldset className="dk-field">
      <legend className="dk-label">{t('chats:watch.types')}</legend>
      {single && any && (
        <label className="aj-check">
          <input type="radio" className="dk-radio" name="au-type" checked={types.length === 0} onChange={() => onChange([])} />
          {t('chats:watch.typeAny')}
        </label>
      )}
      {events.map((ev) => (
        <label key={ev.type} className="aj-check">
          {single
            ? <input type="radio" className="dk-radio" name="au-type" checked={types.length === 1 && types[0] === ev.type} onChange={() => onChange([ev.type])} />
            : <input type="checkbox" className="dk-check" checked={types.includes(ev.type)} onChange={() => toggle(ev.type)} />}
          {ev.label}
        </label>
      ))}
      <p className="dk-hint">{t(single ? 'chats:watch.typeOneHelp' : 'chats:watch.typesHelp')}</p>
    </fieldset>
  )
}
