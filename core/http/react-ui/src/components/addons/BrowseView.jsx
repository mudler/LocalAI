/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import CatalogView from '../catalog/CatalogView'
import { paramsToQuery, queryToParams } from '../catalog/catalogState'
import { AppIcon, UnknownNotice, VersionText } from './AddonBits'
import { Button, Notice, Segmented, StatusChip } from '../ui'
import SideSheet from '../SideSheet'
import { apiUrl } from '../../utils/basePath'
import { useAuth } from '../../context/AuthContext'
import { useAddonConnections } from '../../hooks/useAddonConnections'
import FlowStatus from './InstallFlow'
import { CATEGORIES, addedByEntry, categoryOf, localizeEntry, localizeRecord, sortEntriesByTitle } from './addonState'
import { updateView, entryUpdateNote, updateNoticeSeverity, upgradeAvailability } from './updateState'
import { describeError, describeOutcome } from './errors'
import { useAddonActions } from './useAddonActions'
import { useAddonUpgrade } from './useAddonUpgrade'
import { useOperations } from '../../hooks/useOperations'
import { busyAddonIds } from '../../utils/addonQueue'
import { AddonUpgradeAction, UpgradeConfirm } from './UpgradeControls'
import { UpdateBadge } from '../upgrade/UpgradeBits'

// Library entries for this host. An add-on entry has an Install button and a
// checkbox to add it to a batch: the person reviews the host access of each one
// in the dialog, and the installs then run in the background queue (see
// useInstallQueue). An install does not turn the add-on on; an add-on that is
// installed but off offers Turn on. Backends are not listed here: they belong
// to the Backends page.
export default function BrowseView({ api, adapter, queue }) {
  const { t, i18n } = useTranslation('addons')
  const [params, setParams] = useSearchParams()
  const [installed, setInstalled] = useState({})
  const [reload, setReload] = useState(0)
  // The entries ticked for the batch, by key. Kept as entries so a tick on one
  // page of results survives a move to the next.
  const [selected, setSelected] = useState({})
  const { operations } = useOperations()
  const busy = busyAddonIds(operations)
  const [category, setCategory] = useState('all')
  const { hasFeature, isAdmin } = useAuth()
  // The connector kinds the host serves make an installed add-on a chat app.
  const conns = useAddonConnections({ enabled: hasFeature('chats') })
  const query = paramsToQuery(k => params.get(k))

  const onQueryChange = useCallback((next) => {
    setParams(prev => {
      const out = new URLSearchParams(prev)
      for (const key of ['q', 'source', 'page']) out.delete(key)
      for (const [k, v] of Object.entries(queryToParams(next))) out.set(k, v)
      return out
    }, { replace: true })
  }, [setParams])

  // What is already installed, so an entry says so instead of offering it twice.
  useEffect(() => {
    const ctl = new AbortController()
    api.installed(ctl.signal)
      .then(list => setInstalled(Object.fromEntries(list.map(a => [a.id, a]))))
      .catch(() => { if (!ctl.signal.aborted) setInstalled({}) })
    return () => ctl.abort()
  }, [api, reload, queue.tick])

  const actions = useAddonActions(api, { onSettled: () => setReload(n => n + 1), adapter })

  const upgrade = useAddonUpgrade(api, { onChanged: () => setReload(n => n + 1) })

  // Installed add-ons whose update status was never asked of the library.
  const unchecked = Object.values(installed).filter(a => updateView(a.update).state === 'unknown')
  const [checkingAll, setCheckingAll] = useState(false)
  const checkUnchecked = async () => {
    setCheckingAll(true)
    try {
      for (const addon of unchecked) await upgrade.check(addon)
    } finally {
      setCheckingAll(false)
    }
  }

  // The entry whose details are open in the side sheet.
  const [detail, setDetail] = useState(null)
  const openInstall = (entry) => queue.start([entry])
  const toggle = (entry, on) => setSelected(s => {
    const next = { ...s }
    if (on) next[entry.key] = entry
    else delete next[entry.key]
    return next
  })
  const picked = Object.values(selected)
  const reviewPicked = () => { queue.start(picked); setSelected({}) }

  // What one entry says now: whether it is installed, on, updatable, queued or
  // being installed. The tile and the details sheet read the same answer.
  const stateOf = (raw) => {
    const entry = localizeEntry(raw, i18n.language)
    const have = installed[entry.id] ? localizeRecord(installed[entry.id], i18n.language) : undefined
    const flow = actions.flows[`flow:${entry.key}`]
    const pending = Boolean(actions.unknown[entry.id])
    const working = ['install', 'turn-on'].includes(flow?.step)
    const waiting = busy.has(entry.id)
    const off = have && have.enabled === false
    const updatable = have && updateView(have.update).state === 'update-available'
    const checked = have && !updatable && entryUpdateNote(have.update)
    // An add-on never checked is said once above the grid, not on every card.
    const note = checked && checked.state !== 'unknown' ? { ...checked, severity: updateNoticeSeverity(checked.state) } : null
    const availability = updatable ? upgradeAvailability(have, { isAdmin: true, pending: true, checked: upgrade.checks[have.id]?.phase === 'done' }) : null
    const upgrading = updatable && (pending || upgrade.working(have.id))
    return { entry, have, flow, pending, working, waiting, off, updatable, note, availability, upgrading, adds: addedByEntry(entry) }
  }

  // The one control of an entry: Install, the state it is in, or its update.
  // Installing and turning on are what the tile offers; the queue is the
  // checkbox at the corner of the tile, or a button of the sheet.
  const controls = ({ entry, have, working, pending, waiting, off, updatable, availability, upgrading }, primary = false) => (
    <div className="ao-entry__acts" data-testid="entry-control">
      {!have && !waiting && (
        <Button size="sm" variant={primary ? 'primary' : 'secondary'} icon="download" busy={working} disabled={working || pending} onClick={() => openInstall(entry)} aria-label={t('flow.installNamed', { name: entry.title })}>{t('flow.install')}</Button>
      )}
      {!have && waiting && <StatusChip tone="accent" label={t('queue.inQueue')} testId="entry-queued" />}
      {updatable && (
        <span data-testid="entry-upgrade">
          {availability.startable
            ? <Button size="sm" icon="arrow-up" className="ao-clip" busy={upgrading} disabled={upgrading} onClick={() => upgrade.ask(have)} aria-label={t('updates.upgradeNamed', { name: have.title })} title={t('card.updateTo', { version: updateView(have.update).version })} data-testid="update-upgrade-card">{t('card.updateTo', { version: updateView(have.update).version })}</Button>
            : <AddonUpgradeAction addon={have} pending isAdmin upgrade={upgrade} variant="secondary" working={upgrading} />}
        </span>
      )}
      {have && !updatable && !off && <StatusChip tone="ok" label={t('browse.installedChip')} testId="entry-installed" />}
      {off && (
        <Button size="sm" icon="toggle-on" busy={working} disabled={working || pending} onClick={() => actions.installAndTurnOn(entry, { skipInstall: true })}>{t('apps.start')}</Button>
      )}
    </div>
  )

  const renderEntry = (raw) => {
    const model = stateOf(raw)
    const { entry, have, flow, pending, working, note } = model
    return (
      <article className="ao-entry ao-card" aria-labelledby={`entry-${entry.key}`} data-addon={entry.id}>
        {!model.have && !model.waiting && (
          <label className="ao-card__pick" title={t('queue.select')}>
            <input type="checkbox" className="dk-check" checked={Boolean(selected[entry.key])} disabled={working || pending} onChange={(e) => toggle(entry, e.target.checked)} aria-label={t('queue.selectNamed', { name: entry.title })} data-testid="entry-select" />
          </label>
        )}
        <div className="ao-card__head">
          <AppIcon src={have && have.icon ? apiUrl(have.icon) : ''} id={entry.id} name={entry.title} size={40} />
          <div className="ao-card__id">
            <h3 className="ao-entry__title" id={`entry-${entry.key}`}>
              <button type="button" className="ao-card__open" aria-haspopup="dialog" onClick={() => setDetail(raw)} data-testid="entry-details">{entry.title}</button>
            </h3>
            <p className="ao-card__by"><Icon name="shield" aria-hidden="true" /> {t(entry.policy && entry.policy.requireSignature ? 'meta.signed' : 'meta.checked', { library: entry.sourceId })}</p>
          </div>
        </div>
        {entry.description && <p className="ao-entry__text">{entry.description}</p>}
        {note && (!note.severity
          ? <p className="ao-entry__note" data-testid="entry-update-note" data-state={note.state} data-tone={note.tone}>{t(`updates.state.${note.state}`, { version: note.version })}</p>
          : <Notice className="ao-entry__notice" severity={note.severity} title={t(`updates.state.${note.state}`, { version: note.version })} testId="entry-update-note" data-state={note.state} data-tone={note.tone} />)}
        {pending && <UnknownNotice addonId={entry.id} actions={actions} />}
        {!pending && <FlowStatus flow={flow} name={entry.title} onRetry={flow?.step === 'failed' ? () => actions.installAndTurnOn(entry, { skipInstall: flow.failedStep === 'turn-on' }) : undefined} />}
        {flow && flow.step === 'done' && <p className="ao-entry__note" data-tone="ok" role="status"><Icon name="check-circle" aria-hidden="true" /> {t('browse.installedOn', { name: entry.title })}</p>}
        <div className="ao-card__foot">
          <span className="ao-meta ao-entry__meta"><span className="ao-meta__item"><VersionText version={entry.version} /></span></span>
          {controls(model)}
        </div>
      </article>
    )
  }

  // Updates that were never checked: a quiet line next to the count, with the
  // way to check them now (administrators only).
  const countNote = unchecked.length > 0 ? (
    <span className="ao-unchecked" data-testid="browse-unchecked">
      <span className="ao-unchecked__dot" aria-hidden="true">{'\u00b7'}</span> {t('updates.notCheckedYet')}
      {isAdmin && (
        <Button size="sm" variant="ghost" busy={checkingAll} disabled={checkingAll} onClick={checkUnchecked} data-testid="browse-check-all">{checkingAll ? t('updates.checkingAll') : t('updates.checkNowShort')}</Button>
      )}
    </span>
  ) : null
  const categories = ['all', ...CATEGORIES]
  const toolbar = (
    <Segmented
      options={categories.map(id => ({ id, label: t(`browse.category.${id}`) }))}
      value={category}
      onChange={setCategory}
      label={t('browse.category.label')}
    />
  )
  const inCategory = (entries) => (category === 'all' ? entries : entries.filter(e => categoryOf(e, { connector: conns.addonIds.has(e.id) }) === category))

  return (
    <>
      {picked.length > 0 && (
        <div className="ao-selbar" role="region" aria-label={t('queue.selectionLabel')} data-testid="queue-selection">
          <span className="ao-selbar__text">{t('queue.selected', { count: picked.length })}</span>
          <Button variant="primary" size="sm" icon="download" onClick={reviewPicked} data-testid="queue-review">{t('queue.reviewPicked')}</Button>
          <Button variant="ghost" size="sm" onClick={() => setSelected({})} data-testid="queue-clear">{t('queue.clear')}</Button>
        </div>
      )}
      <CatalogView
        adapter={adapter}
        query={query}
        onQueryChange={onQueryChange}
        renderEntry={renderEntry}
        filterEntries={inCategory}
        toolbar={toolbar}
        countExtra={countNote}
        listClassName="ao-cards"
        orderEntries={entries => sortEntriesByTitle(entries, i18n.language)}
        reloadToken={reload}
        describeError={e => describeError(e, t)}
        searchLabel={t('browse.search')}
        emptyTitle={t('browse.emptyTitle')}
        emptyText={t('browse.emptyBody')}
      />
      {detail && <DetailsSheet {...stateOf(detail)} picked={Boolean(selected[localizeEntry(detail, i18n.language).key])} onToggle={(entry, on) => toggle(entry, on)} controls={controls} onClose={() => setDetail(null)} />}
      <UpgradeConfirm upgrade={upgrade} />
    </>
  )
}

// The details of an entry in a side sheet, so the grid never reflows: what it
// is made for, what it adds, how it is verified and which build it is. They come
// from the library entry the list already has. The sheet offers the same
// control as the tile, and the queue as a button.
function DetailsSheet({ entry: e, have, adds, picked, onToggle, controls, onClose, ...model }) {
  const { t } = useTranslation('addons')
  const state = { entry: e, have, ...model }
  return (
    <SideSheet
      title={e.title}
      description={t(e.policy && e.policy.requireSignature ? 'meta.signed' : 'meta.checked', { library: e.sourceId })}
      onClose={onClose}
      closeLabel={t('drawer.close')}
      testId="entry-sheet"
      labelId="entry-sheet-title"
      footer={(
        <>
          {!have && !model.waiting && (
            <Button size="sm" variant={picked ? 'secondary' : 'ghost'} onClick={() => onToggle(e, !picked)} aria-pressed={picked} data-testid="sheet-queue">{picked ? t('queue.remove') : t('queue.add')}</Button>
          )}
          {controls(state, true)}
        </>
      )}
    >
      <div className="ao-sheet" data-testid="entry-details-body">
        <div className="ao-sheet__id">
          <AppIcon src={have && have.icon ? apiUrl(have.icon) : ''} id={e.id} name={e.title} size={56} />
          <span className="ao-meta"><span className="ao-meta__item"><VersionText version={e.version} /></span></span>
        </div>
        {e.description && <p className="ao-sheet__text">{e.description}</p>}
        <section className="ao-sheet__section" aria-labelledby="entry-sheet-adds">
          <h4 className="ao-first__label" id="entry-sheet-adds">{t('browse.adds')}</h4>
          <ul className="ao-adds">
            {adds.page && <li><Icon name="file" aria-hidden="true" /><span data-testid="entry-adds">{t('card.addsPage')}</span></li>}
            {adds.tools > 0 && <li><Icon name="wrench" aria-hidden="true" /><span data-testid="entry-tools">{t('card.addsTools', { count: adds.tools })}</span></li>}
            {!adds.page && adds.tools === 0 && <li><Icon name="info" aria-hidden="true" /><span>{t('preview.addsNothing')}</span></li>}
          </ul>
        </section>
        {have && have.version !== e.version && !model.updatable && <p className="ao-entry__note" data-testid="entry-have">{t('browse.installedOther', { version: have.version })}</p>}
        <section className="ao-sheet__section" aria-labelledby="entry-sheet-facts">
          <h4 className="ao-first__label" id="entry-sheet-facts">{t('browse.details')}</h4>
          <dl className="dk-kv ao-kv">
            <dt>{t('preview.id')}</dt><dd className="dk-mono">{e.id}</dd>
            <dt>{t('browse.kindLabel')}</dt><dd data-testid="details-kind">{t(`browse.kind.${e.kind}`, { defaultValue: e.kind })}</dd>
            <dt>{t('trust.version')}</dt><dd className="ao-wrap" data-testid="details-version">{e.version}</dd>
            {e.alias && (<><dt>{t('browse.alias')}</dt><dd className="dk-mono">{e.alias}</dd></>)}
            <dt>{t('trust.library')}</dt><dd>{e.sourceId}</dd>
            {e.channel && (<><dt>{t('trust.channel')}</dt><dd>{e.channel}</dd></>)}
            <dt>{t('trust.platform')}</dt><dd>{e.platform.os}/{e.platform.arch}</dd>
            <dt>{t('trust.verification')}</dt><dd>{e.policy.requireSignature ? t('trust.signatureRequired') : t('trust.digestOnly')}</dd>
            {e.policy.requireSignature && (<><dt>{t('trust.issuer')}</dt><dd className="dk-mono ao-wrap">{e.policy.issuer}</dd><dt>{t('trust.identity')}</dt><dd className="dk-mono ao-wrap">{e.policy.identity || e.policy.identityRegex}</dd></>)}
            {e.policy.requireSignature && e.policy.sourceRepository && (<><dt>{t('trust.sourceRepository')}</dt><dd className="dk-mono ao-wrap">{e.policy.sourceRepository}</dd></>)}
            <dt>{t('trust.digest')}</dt><dd className="dk-mono ao-wrap">{e.digest}</dd>
            {have && (<><dt>{t('browse.installedState')}</dt><dd>{t('browse.installedDetail', { version: have.version, generation: have.generation })}</dd></>)}
          </dl>
        </section>
      </div>
    </SideSheet>
  )
}
