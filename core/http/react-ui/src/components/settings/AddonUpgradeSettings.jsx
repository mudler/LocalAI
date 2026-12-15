import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { createHostSettingsClient } from '../../utils/hostSettingsClient'
import { createAddonsApi } from '../../utils/addonsApi'
import { apiUrl } from '../../utils/basePath'
import { useHostSettings } from '../../hooks/useHostSettings'

// The owner's switch for updating add-ons by themselves. The words are
// translated (admin.json, settings.addonUpdates); the setting key stays
// auto_upgrade_addons. It is drawn like every other row of the Settings page
// (st-row, dk-switch, dk-btn), in the Add-ons group.
export default function AddonUpgradeSettings() {
  const { t } = useTranslation('admin')
  const client = useMemo(() => createHostSettingsClient({ api: createAddonsApi({ base: apiUrl }) }), [])
  const owner = useHostSettings(client, 'automatic-upgrades')
  const checked = owner.draft?.auto_upgrade_addons ?? false
  const disabled = !owner.snapshot || owner.busy || !!owner.error
  return <section aria-label={t('settings.addonUpdates.label')} data-testid="owner-upgrade-settings" className="st-owner">
    <div className="st-row" data-bool data-field="auto_upgrade_addons">
      <div className="st-row__main">
        <div className="st-row__title">
          <label id="st-owner-auto-upgrade-label" className="st-row__label">{t('settings.autoUpgradeAddons')}</label>
        </div>
        <p className="st-row__desc">{t('settings.addonUpdates.note')}</p>
        {owner.snapshot && <div className="st-row__meta"><span>{t('settings.addonUpdates.policy', { revision: owner.snapshot.revision })}</span></div>}
      </div>
      <div className="st-row__control" data-kind="bool">
        <button type="button" role="switch" className="dk-switch" aria-checked={checked} aria-labelledby="st-owner-auto-upgrade-label"
          disabled={disabled} onClick={() => owner.setDraft({ ...owner.draft, auto_upgrade_addons: !checked })} />
      </div>
    </div>
    {owner.error && <div role="alert" className="st-owner__error">{t('settings.addonUpdates.unavailable', { message: owner.error.message })}
      <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" disabled={owner.busy} onClick={owner.reload}>{t('settings.addonUpdates.reload')}</button>
      {owner.uncertain && <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" disabled={owner.busy} onClick={() => owner.save({})}>{t('settings.addonUpdates.retry')}</button>}
    </div>}
    <div className="st-owner__foot">
      <button type="button" className="dk-btn dk-btn--primary dk-btn--sm"
        disabled={disabled || owner.draft.auto_upgrade_addons === owner.snapshot.policy.auto_upgrade_addons}
        onClick={() => owner.save({ auto_upgrade_addons: owner.draft.auto_upgrade_addons })}>{t('settings.addonUpdates.apply')}</button>
    </div>
  </section>
}
