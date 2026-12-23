/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, SearchField, Segmented, Switch, Tag } from '../../ui'
import { apiUrl } from '../../../utils/basePath'
import { TOOL_FILTERS, copiedTicks, filterTools, groupTools, runTools, switchTools, tick, tickCounts, toolFacts } from '../../../addons/delegationModel'
import FollowOffer from './FollowOffer'
import { list } from './words'

// The tools of one agent for the runs of the add-on: search, groups by where
// each comes from and a filter on reading or changing. A list is ticked, with
// bulk ticks: a bulk tick touches only the tools in view, never one that reads
// the person's own files, and opening a group shows what it ticked. An agent
// whose runs follow it has every tool on, with a switch to turn each off.
//
//   read      { tools } of the agent
//   row       { toolMode, agentTools, excluded } of the draft; onChange takes
//             the changed fields
//   listed    the stored names, which a switch back on lists again
//   offer     the add-on takes "follow the agent", so a list offers it
//   changed   names marked as changed since the person chose
//   others    [{ id, name, tools, ticked }] to copy ticks from
export default function ToolPicker({ app, title, agent, read, row, onChange, listed = [], offer = false, busy = false, changed = new Set(), others = [], newTab = false }) {
  const editor = `/app/agents/${encodeURIComponent(agent)}/edit`
  const { t, i18n } = useTranslation('addons')
  const follows = row.toolMode === 'inherit'
  const ticked = runTools(read, row)
  const setTicked = (names) => onChange({ agentTools: names })
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const [open, setOpen] = useState({})
  // A stand-in is not a tool: it says which add-on cannot work now.
  const standIns = read.tools.filter(tool => tool.standIn).map(tool => tool.source || tool.name)
  const facts = read.tools.filter(tool => !tool.standIn).map(tool => ({ ...toolFacts(tool, { addonId: app.id, addonTitle: title }), unavailable: Boolean(tool.unavailable) }))
  const shown = filterTools(facts, query, filter)
  const groups = groupTools(shown)
  const all = groupTools(facts)
  const counts = tickCounts(facts, ticked)
  const firstOpen = all[0]?.id
  const isOpen = (id) => Boolean(query.trim()) || (open[id] ?? (follows || id === firstOpen))
  const reads = facts.filter(f => !f.writes && !f.private).map(f => f.name)

  return (
    <>
      {offer && row.toolMode === 'list' && <FollowOffer app={app} title={title} read={read} row={row} busy={busy} onChange={onChange} />}
      {standIns.length > 0 && (
        <Callout tone="warn" testId="tools-standin">{t(follows ? 'picker.standInFollows' : 'picker.standInList', { names: list(standIns, i18n.language) })}</Callout>
      )}
      {!follows && others.length > 0 && (
        <div className="ao-picker__copy">
          {others.map(o => (
            <Button key={o.id} size="sm" variant="ghost" icon="copy" disabled={busy} data-testid={`tool-copy-${o.id}`}
              onClick={() => setTicked(copiedTicks({ tools: o.tools, ticked: o.ticked }, read.tools))}>
              {t('picker.copy', { name: o.name })}
            </Button>
          ))}
        </div>
      )}
      {facts.length === 0 && <p className="ao-note">{t('delegation.noTools')}</p>}
      {facts.length > 0 && (
        <>
          <div className="ao-picker__bar">
            <SearchField value={query} onChange={setQuery} label={t('picker.search')} testId="tool-search" />
            <Segmented
              label={t('picker.filterLabel')}
              value={filter}
              onChange={setFilter}
              options={TOOL_FILTERS.map(id => ({ id, label: t(`picker.filter.${id}`), count: id === 'read' ? counts.reads : id === 'write' ? counts.writes : undefined }))}
            />
          </div>
          <div className="ao-picker__bar">
            <p className="ao-picker__count" role="status" data-testid="tool-count">
              <strong>{t(follows ? 'picker.on' : 'picker.ticked', { ticked: counts.ticked, total: counts.total })}</strong> {t('picker.split', { read: counts.read, write: counts.write })}
            </p>
            {!follows && <>
            <Button size="sm" icon="checklist" disabled={busy || reads.length === 0} onClick={() => setTicked(tick(ticked, reads, true))} data-testid="tool-tick-reads">{t('picker.tickReads')}</Button>
            <Button size="sm" variant="ghost" disabled={busy || counts.ticked === 0} onClick={() => setTicked([])} data-testid="tool-untick-all">{t('picker.untickAll')}</Button>
            </>}
          </div>
        </>
      )}
      {groups.map(group => (
        <Group
          key={group.id}
          group={group}
          total={all.find(g => g.id === group.id).tools}
          ticked={ticked}
          changed={changed}
          open={isOpen(group.id)}
          busy={busy}
          onOpen={(value) => setOpen(o => ({ ...o, [group.id]: value }))}
          follows={follows}
          onTick={(names, on) => (follows ? onChange(switchTools(read, row, names, on, listed)) : setTicked(tick(ticked, names, on)))}
        />
      ))}
      {facts.length > 0 && shown.length === 0 && (
        <EmptyState
          variant="no-results"
          title={query.trim() ? t('picker.noMatch', { query: query.trim() }) : t('picker.noneInFilter')}
          body={t('picker.noMatchBody')}
          actions={(
            <>
              {newTab
                ? <Button size="sm" icon="external-link" href={apiUrl(editor)} target="_blank" rel="noreferrer">{t('setup.openAgent')}</Button>
                : <Button size="sm" icon="external-link" to={editor}>{t('setup.openAgent')}</Button>}
              <Button size="sm" variant="ghost" onClick={() => { setQuery(''); setFilter('all') }}>{t('apps.clearSearch')}</Button>
            </>
          )}
        />
      )}
    </>
  )
}

function Group({ group, total, ticked, changed, open, busy, onOpen, onTick, follows }) {
  const { t } = useTranslation('addons')
  const box = useRef(null)
  const bodyId = useId()
  const names = group.tools.map(f => f.name)
  // The group box never ticks a tool that reads the person's own files.
  const bulk = group.tools.filter(f => !f.private).map(f => f.name)
  const onHere = names.filter(n => ticked.includes(n)).length
  const all = bulk.length > 0 && bulk.every(n => ticked.includes(n))
  const some = onHere > 0 && !all
  useEffect(() => { if (box.current) box.current.indeterminate = some }, [some])
  const label = group.mine ? t('picker.from', { name: group.source }) : group.source || t(group.kind === 'builtin' ? 'picker.kind.builtin' : 'picker.kind.other')
  const kind = group.mine ? t('picker.kind.mine') : group.source ? t(`picker.kind.${group.kind}`) : ''
  const reads = group.tools.filter(f => !f.writes && !f.private && !ticked.includes(f.name)).map(f => f.name)
  return (
    <section className="ao-toolgroup" data-testid="tool-group" data-group={group.id}>
      <header className="ao-toolgroup__head">
        <Button size="sm" variant="ghost" icon={open ? 'chevron-down' : 'chevron-right'} aria-expanded={open} aria-controls={bodyId} aria-label={t(open ? 'picker.fold' : 'picker.unfold', { name: label })} onClick={() => onOpen(!open)} />
        {!follows && (
          <input
            ref={box} type="checkbox" className="dk-check" checked={all} disabled={busy || (bulk.length === 0 && onHere === 0)}
            aria-label={t('picker.tickGroup', { name: label })}
            onChange={(e) => { const on = e.target.checked && bulk.length > 0; onTick(on ? bulk : names, on); if (on) onOpen(true) }}
          />
        )}
        <h4 className="ao-toolgroup__name">{label} {kind && <span className="ao-note">{kind}</span>}</h4>
        <span className="ao-note ao-toolgroup__count">{t(follows ? 'picker.groupOn' : 'picker.groupCount', { ticked: total.filter(f => ticked.includes(f.name)).length, count: total.length })}</span>
        {!follows && open && reads.length > 0 && <Button size="sm" variant="ghost" disabled={busy} onClick={() => onTick(reads, true)}>{t('picker.tickGroupReads', { count: reads.length })}</Button>}
      </header>
      {open && (
        <ul className="ao-toollist" id={bodyId}>
          {group.tools.map(f => (
            <li key={f.name} className="ao-tool">
              <label className="dk-choice ao-choice">
                {follows
                  ? <Switch checked={ticked.includes(f.name)} disabled={busy} label={f.title} onChange={(on) => onTick([f.name], on)} testId={`delegation-tool-${f.name}`} />
                  : <input type="checkbox" className="dk-check" checked={ticked.includes(f.name)} disabled={busy} onChange={(e) => onTick([f.name], e.target.checked)} data-testid={`delegation-tool-${f.name}`} />}
                <span className="ao-tool__text">
                  <span className="ao-tool__title">{f.title}{f.short !== f.title && <code className="ao-tool__name" title={f.name}>{f.short}</code>}</span>
                  {f.description && <span className="ao-note ao-tool__desc">{f.description}</span>}
                  {f.private && <span className="ao-note ao-tool__private" data-testid={`delegation-tool-private-${f.name}`}>{t('picker.private')}</span>}
                </span>
              </label>
              <span className="ao-tool__marks">
                {changed.has(f.name) && <Tag tone="accent" testId={`delegation-tool-changed-${f.name}`}>{t('picker.changed')}</Tag>}
                {f.unavailable
                  ? <Tag tone="warn" icon="clock" testId={`delegation-tool-unavailable-${f.name}`}>{t('picker.unavailableNow')}</Tag>
                  : f.writes
                  ? <Tag tone="warn" icon="warning" title={t('picker.writes')} testId={`delegation-tool-writes-${f.name}`}><span className="ao-tool__kind">{t('picker.writes')}</span></Tag>
                  : <Tag icon={f.private ? 'lock' : 'book'} title={t(f.private ? 'picker.readsYours' : 'picker.reads')}><span className="ao-tool__kind">{t(f.private ? 'picker.readsYours' : 'picker.reads')}</span></Tag>}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
