/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Trans, useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, SkeletonRows } from '../ui'
import { AppIcon, EntryAdds, VersionText } from './AddonBits'
import { featuredEntries, localizeEntry } from './addonState'
import { describeError } from './errors'
import { useAuth } from '../../context/AuthContext'

// Nothing is installed yet. An administrator sees what add-ons are for, the
// way to find them, and three add-ons from the sources as rows with Install:
// the review of the host access, then the install runs in the background queue.
export default function FirstRun({ adapter, queue }) {
  const { t, i18n } = useTranslation('addons')
  const [state, setState] = useState({ status: 'loading', entries: [], error: null })

  useEffect(() => {
    const ctl = new AbortController()
    adapter.search({ text: '', sourceId: '', page: 1 }, ctl.signal)
      .then(out => setState({ status: 'ready', entries: featuredEntries(out.entries), error: null }))
      .catch(error => { if (!ctl.signal.aborted) setState({ status: 'error', entries: [], error }) })
    return () => ctl.abort()
  }, [adapter])

  const busy = (entry) => queue.busy.has(entry.id)
  const none = state.status === 'ready' && state.entries.length === 0

  return (
    <section className="ao-first" data-testid="addons-first-run" aria-labelledby="ao-first-title">
      <EmptyState
        title={<span id="ao-first-title">{t('apps.firstRun.title')}</span>}
        body={t('apps.firstRun.lead')}
        facts={[{ text: t('apps.firstRun.factChecked') }, { text: t('apps.firstRun.factRemove') }]}
        actions={(
          <>
            <Button variant="primary" icon="store" to="/app/addons?tab=browse" data-testid="addons-first-run-browse">{t('apps.firstRun.browse')}</Button>
            {none && <Button variant="ghost" to="/app/addons?tab=libraries">{t('tabs.libraries')}</Button>}
          </>
        )}
      />
      <PagesHint />
      {state.status === 'loading' && <SkeletonRows count={3} label={t('catalog.loading')} />}
      {state.status === 'error' && <Callout tone="error" role="alert">{t('apps.firstRun.featuredFailed')} {describeError(state.error, t)}</Callout>}
      {none && <p className="ao-quiet ao-first__none" data-testid="first-run-none">{t('apps.firstRun.noFeatured')}</p>}
      {state.entries.length > 0 && (
        <>
          <h3 className="ao-first__label">{t('apps.firstRun.featuredLabel')}</h3>
          <ul className="ao-featured" aria-label={t('apps.firstRun.featuredLabel')} data-testid="featured">
            {state.entries.map(raw => localizeEntry(raw, i18n.language)).map(entry => (
              <li key={entry.key} className="ao-entry ao-featured__item" data-addon={entry.id}>
                <AppIcon src="" id={entry.id} name={entry.title} />
                <div className="ao-entry__body">
                  <div className="ao-entry__head"><h4 className="ao-entry__title">{entry.title}</h4></div>
                  {entry.description && <p className="ao-entry__text">{entry.description}</p>}
                  <div className="ao-entry__line">
                    <EntryAdds entry={entry} />
                    <span className="ao-meta"><span className="ao-meta__item"><VersionText version={entry.version} /></span></span>
                  </div>
                </div>
                <div className="ao-entry__acts">
                  <Button size="sm" icon="download" busy={busy(entry)} disabled={busy(entry)} onClick={() => queue.start([entry])} aria-label={t('flow.installNamed', { name: entry.title })}>{t('flow.install')}</Button>
                </div>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}

// Add-ons and Pages are one family: installed software here, pages a person or
// an agent made on the Pages screen. An empty list says where the other kind
// lives, so the header does not have to.
export function PagesHint() {
  const { t } = useTranslation('addons')
  const { hasFeature } = useAuth()
  if (!(hasFeature('chats') && hasFeature('pages'))) return null
  return <p className="ao-quiet ao-family" data-testid="addons-pages-hint"><Trans t={t} i18nKey="family.pages" components={{ go: <Link to="/app/pages" /> }} /></p>
}
