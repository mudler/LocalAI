/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../ui'
import { useToastAnchor } from '../../Toast'
import { agentName, keptAgents, newDefaults } from '../../../addons/delegationModel'
import { bindingOf, changeWords, destinationWarning, grantTitle, list } from './words'

// The bar that stays in view while the draft holds something the server has
// not seen: what it is, Discard and Save. A choice that only has to be
// confirmed has nothing to discard.
export default function SaveBar({ setup }) {
  const { t, i18n } = useTranslation('addons')
  if (!setup.view || !(setup.dirty || setup.confirm)) return null
  return <Bar setup={setup} t={t} language={i18n.language} />
}

function Bar({ setup, t, language }) {
  const ref = useRef(null)
  // Toasts stay above the bar.
  useToastAnchor(ref)
  const { changes, view, busy, blocked } = setup
  // A save confirms a chosen agent as it is now, also one that may do more
  // than before: say what. Not the ones it leaves waiting (keep).
  const confirms = view ? keptAgents(view).filter(a => a.reconfirm && !setup.keep.has(a.agent) && setup.picks.some(r => r.agent === a.agent)) : []
  // Chats that the save makes a default: say who will read what goes there.
  const reaches = view ? newDefaults(view, setup.draft.connections).map(c => bindingOf(view, c.binding)) : []
  return (
    <section className="ao-savebar" ref={ref} aria-label={t('setup.bar.label')} data-testid="delegation-savebar">
      <p className="ao-savebar__what" role="status">
        {setup.dirty
          ? <><strong>{t('setup.bar.unsaved', { count: changes.length })}</strong> {changes.map(c => changeWords(c, view, t, language)).join('; ')}</>
          : <strong>{t('setup.bar.confirm')}</strong>}
        {reaches.map(b => (
          <span key={b.id} className="ao-block ao-warn-text" data-testid="delegation-save-destination">
            {destinationWarning(view, b.notifyLabel || b.notifyUsing?.chat, b, t, language)}
          </span>
        ))}
        {confirms.map(a => (
          <span key={a.agent} className="ao-block ao-warn-text" data-testid="delegation-save-confirms">
            {t('panel.confirmsOther', {
              agent: agentName(view, a.agent),
              grants: list((setup.choices[a.agent]?.acts || []).map(g => grantTitle(t, g)), language) || t('delegation.none'),
            })}
          </span>
        ))}
      </p>
      <div className="ao-savebar__acts">
        {setup.dirty && <Button variant="ghost" disabled={busy} onClick={setup.discard} data-testid="delegation-discard">{t('setup.bar.discard')}</Button>}
        <Button variant="primary" busy={busy} disabled={busy || blocked} onClick={setup.save} data-testid="delegation-save">{t('setup.bar.save')}</Button>
      </div>
    </section>
  )
}
