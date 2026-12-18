/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../../ui'
import { addedBySwitch, followAgent, toolFacts } from '../../../addons/delegationModel'
import { list } from './words'

// The offer to change a ticked list for "follow the agent", with what that
// adds, before anything is saved.
export default function FollowOffer({ app, title, read, row, busy, onChange }) {
  const { t, i18n } = useTranslation('addons')
  const added = addedBySwitch(read, row)
  const names = added.map(n => toolFacts(read.tools.find(x => x.name === n), { addonId: app.id, addonTitle: title }).title)
  return (
    <Callout testId="follow-offer" title={t('follow.title')}
      actions={<Button size="sm" disabled={busy} onClick={() => onChange(followAgent())} data-testid="follow-switch">{t('follow.switch')}</Button>}>
      <span className="ao-block">{t('follow.text')}</span>
      <span className="ao-block" data-testid="follow-adds">
        {added.length ? t('follow.adds', { count: added.length, names: list(names, i18n.language) }) : t('follow.addsNone')}
      </span>
    </Callout>
  )
}
