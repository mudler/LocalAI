/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../../Icon'
import { Button } from '../../ui'
import { apiUrl } from '../../../utils/basePath'
import AddonSkills from '../AddonSkills'
import ConnectionList from '../ConnectionList'
import { addedByAddon, localizedText, screenshotsOf } from '../addonState'
import { SetupChip } from './SummaryRail'
import { allowedLines } from './words'

// What the add-on is and adds, with where the person's setup stands first.
export default function OverviewTab({ app, language, links, isAdmin, setup, state, connections, agents, kinds, onSetup }) {
  const { t, i18n } = useTranslation('addons')
  const description = localizedText(app, 'description', language)
  const added = addedByAddon(app)
  const shots = screenshotsOf(app)
  const lines = setup.status === 'ready' ? allowedLines(setup, app, t, i18n.language) : []
  return (
    <div className="ao-overview">
      {setup.anyAsk && setup.status === 'ready' && (
        <section className="ao-box" aria-labelledby="ao-overview-setup" data-testid="overview-setup">
          <header className="ao-box__head">
            <h3 id="ao-overview-setup" className="ao-box__title">{t('page.tab.setup')}</h3>
            <SetupChip state={state} />
          </header>
          {/* The tools are counted in the rail: here, who does what. */}
          {lines.length
            ? <ul className="ao-overview__lines">{lines.filter(l => l.id !== 'tools').map(l => <li key={l.id}><strong>{l.title}:</strong> {l.text}</li>)}</ul>
            : <p className="ao-overview__text">{t('rail.nothing')}</p>}
          <div><Button size="sm" icon="sliders" onClick={onSetup} data-testid="overview-setup-open">{t(state === 'unset' ? 'setup.start' : 'permissions.change')}</Button></div>
        </section>
      )}
      {description && <p className="ao-overview__text">{description}</p>}
      {shots.length > 0 && (
        <ul className="ao-shots" data-testid="addon-shots" aria-label={t('preview.screenshots')}>
          {shots.map(src => <li key={src}><img src={apiUrl(src)} alt="" loading="lazy" decoding="async" /></li>)}
        </ul>
      )}
      <section className="ao-box" aria-labelledby="ao-pane-adds">
        <h3 className="ao-box__title" id="ao-pane-adds">{t('preview.adds')}</h3>
        <ul className="ao-adds">
          {added.page && (
            <li data-testid="app-page">
              <Icon name="file" aria-hidden="true" />
              <span>
                {t('preview.page')}
                {links.length > 0 && (
                  <span className="ao-adds__ids">
                    {links.map(link => <Button key={link.path} variant="ghost" size="sm" iconEnd="arrow-right" to={link.path}>{link.label}</Button>)}
                  </span>
                )}
              </span>
            </li>
          )}
          {added.tools > 0 && (
            <li data-testid="app-tools">
              <Icon name="wrench" aria-hidden="true" />
              <span>
                {t('card.chatTools', { count: added.tools })}
                {added.toolNames.length > 0 && <span className="ao-adds__ids"><span className="dk-mono">{added.toolNames.join(', ')}</span>{added.toolsMore > 0 ? ` ${t('apps.toolsMore', { count: added.toolsMore })}` : ''}</span>}
              </span>
            </li>
          )}
          {!added.page && added.tools === 0 && <li className="ao-quiet">{t('preview.addsNothing')}</li>}
        </ul>
        {!added.page && <p className="ao-note">{t('apps.headless')}</p>}
        <AddonSkills app={app} isAdmin={isAdmin} />
      </section>
      {(connections.length > 0 || kinds.some(k => k.addon === app.id)) && (
        <div className="ao-box"><ConnectionList app={app} connections={connections} agents={agents} kinds={kinds} /></div>
      )}
    </div>
  )
}
