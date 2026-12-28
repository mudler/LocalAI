/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { isLoopbackAddress, shareLinkAddress, withShareLinkAddress } from '../../utils/shareLink'
import { Callout } from '../ui'
import Icon from '../Icon'
import CommandBlock from './CommandBlock'

// The share link of a minted join token: the other LocalAI instance pastes it
// on its Join another instance page. The address in the link is the one the
// server guessed, so the person can change it; only that part of the link is
// rebuilt. Draw it with a key of the token, so a new token resets the field.
export default function ShareLinkPanel({ link, expired = false, addToast }) {
  const { t } = useTranslation('cluster')
  const [address, setAddress] = useState(() => shareLinkAddress(link))
  const shown = withShareLinkAddress(link, address)
  return (
    <section className="aw-invite" aria-labelledby="aw-share-title" data-testid="share-link-panel">
      <h3 className="aw-invite__title" id="aw-share-title"><Icon name="share" /> {t('shareLink.title')}</h3>
      <p className="aw-hint">{t('shareLink.note')}</p>
      <div className="aw-token__field">
        <label className="aw-label" htmlFor="aw-share-address">{t('shareLink.address')}</label>
        <input
          id="aw-share-address" className="dk-input dk-input--mono" value={address} spellCheck={false} autoComplete="off"
          onChange={event => setAddress(event.target.value)} data-testid="share-link-address"
        />
      </div>
      {isLoopbackAddress(address) && <Callout tone="warn" testId="share-link-loopback">{t('shareLink.loopback')}</Callout>}
      <CommandBlock command={shown} label={t('shareLink.title')} addToast={addToast} disabled={expired} />
    </section>
  )
}
