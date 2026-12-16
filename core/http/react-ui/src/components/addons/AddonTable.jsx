/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { apiUrl } from '../../utils/basePath'
import { AppIcon, BuiltinIcon, VersionText } from './AddonBits'
import AddonMenu from './AddonMenu'
import { RowAction, RowState } from './AddonRow'
import { addedByAddon } from './addonState'
import { ariaSort } from './addonTableModel'

// The installed add-ons as a table: one row each, with a column for what it
// is, its state, what it adds, its version and its source. Name, State and
// Version sort; a click on the header goes up, down, then back to the order of
// the list. A leading checkbox column selects rows for the bulk actions. A row
// of a built-in page has nothing to select. Every control is a native button
// or checkbox, so the keyboard works as it does everywhere else.
//
//   rows       the tiles to draw, already sorted
//   describe   (tile) => the row facts of AppsView (rec, attention, ...)
//   selected   Set of selected ids; onToggle(id), onToggleAll(ids, on)
//   bulk       the run of a bulk action, to show the state of each row
//   renderRow  (tile) => the props AppsView builds for a row (upgrade control, operation)
export default function AddonTable({ rows, titleOf, describe, selected, onToggle, onToggleAll, sort, onSort, bulk, rowProps, onOpenDetail }) {
  const { t } = useTranslation('addons')
  const selectable = rows.filter(tile => tile.app)
  const picked = selectable.filter(tile => selected.has(tile.id)).length
  const all = selectable.length > 0 && picked === selectable.length
  const head = useRef(null)
  useEffect(() => { if (head.current) head.current.indeterminate = picked > 0 && !all }, [picked, all])
  const sortable = (key, label) => (
    <th scope="col" aria-sort={ariaSort(sort, key)} className="ao-table__th">
      <button type="button" className="ao-table__sort" onClick={() => onSort(key)} data-testid={`sort-${key}`}>
        {label}
        <Icon name={sort && sort.key === key && sort.dir === 'desc' ? 'chevron-down' : 'chevron-up'} aria-hidden="true" className="ao-table__sorticon" />
      </button>
    </th>
  )
  return (
    <div className="ao-table-wrap">
      <table className="ao-table" aria-label={t('table.label')} data-testid="addons-table">
        <thead>
          <tr>
            <th scope="col" className="ao-table__check">
              <input ref={head} type="checkbox" className="dk-check" checked={all} disabled={selectable.length === 0} onChange={(e) => onToggleAll(selectable.map(x => x.id), e.target.checked)} aria-label={t('table.selectAll')} data-testid="select-all" />
            </th>
            {sortable('name', t('table.name'))}
            {sortable('state', t('table.state'))}
            <th scope="col" className="ao-table__th">{t('table.adds')}</th>
            {sortable('version', t('table.version'))}
            <th scope="col" className="ao-table__th">{t('table.source')}</th>
            <th scope="col" className="ao-table__th ao-table__acts"><span className="dk-sr-only">{t('table.actions')}</span></th>
          </tr>
        </thead>
        <tbody>
          {rows.map(tile => {
            const facts = describe(tile)
            const props = rowProps(tile)
            const title = titleOf(tile)
            const app = tile.app
            const added = app ? addedByAddon(app) : { page: true, tools: 0 }
            const row = bulk && bulk.status[tile.id]
            return (
              <tr key={tile.id} className={selected.has(tile.id) ? 'is-selected' : undefined} data-testid="addon-row" data-app={tile.id} data-state={tile.state} data-attention={props.attention || undefined} data-bulk={row ? row.phase : undefined}>
                <td className="ao-table__check">
                  {app && <input type="checkbox" className="dk-check" checked={selected.has(tile.id)} onChange={() => onToggle(tile.id)} aria-label={t('table.selectNamed', { name: title })} data-testid="select-row" />}
                </td>
                <th scope="row" className="ao-table__name">
                  <button type="button" className="ao-table__open" onClick={() => onOpenDetail(tile.id)} aria-label={t('table.openNamed', { name: title })}>
                    {tile.source === 'builtin'
                      ? <BuiltinIcon name={tile.iconName} size={32} />
                      : <AppIcon src={tile.icon ? apiUrl(tile.icon) : ''} id={tile.id} name={title} size={32} />}
                    <span className="ao-table__title">{title}</span>
                  </button>
                </th>
                <td className="ao-table__state">
                  <RowState tile={tile} attention={props.attention} needsSetup={props.needsSetup} updateVersion={props.updateVersion} waitingApproval={props.waitingApproval} upgrading={props.upgrading} />
                  {row && <BulkState row={row} />}
                  {props.operation && <div className="ao-table__op">{props.operation}</div>}
                  {props.upgrade && !props.upgradeInline && <div className="ao-table__op" data-testid="tile-upgrade">{props.upgrade}</div>}
                </td>
                <td className="ao-table__adds">
                  {added.page && <span className="ao-meta__item"><Icon name="file" aria-hidden="true" /> {t('table.page')}</span>}
                  {added.tools > 0 && <span className="ao-meta__item"><Icon name="wrench" aria-hidden="true" /> {t('card.chatTools', { count: added.tools })}</span>}
                  {!added.page && added.tools === 0 && <span className="ao-quiet">{'—'}</span>}
                </td>
                <td className="ao-table__version">{app ? <VersionText version={app.version} /> : <span className="ao-quiet">{'—'}</span>}</td>
                <td className="ao-table__source">{app ? (props.sourceId || <span className="ao-quiet">{'—'}</span>) : t('meta.builtin')}</td>
                <td className="ao-table__acts">
                  <span className="ao-tile__side">
                    <RowAction tile={tile} attention={props.attention} needsSetup={props.needsSetup} waitingApproval={props.waitingApproval} upgrade={props.upgrade} upgradeInline={props.upgradeInline} onOpenDetail={onOpenDetail} onApprove={props.onApprove} busy={props.approveBusy} />
                    <AddonMenu
                      name={title}
                      pinned={props.pinned}
                      onPin={() => props.onPin(tile.id)}
                      onMove={props.pinned ? (delta) => props.onMove(tile.id, delta) : undefined}
                      onDetails={() => onOpenDetail(tile.id)}
                      onRemove={props.onRemove && app ? () => props.onRemove(tile) : undefined}
                    />
                  </span>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// What a bulk run says about one row: waiting its turn, at work, done, or the
// words of the failure. It stays until the person closes the run.
function BulkState({ row }) {
  const { t } = useTranslation('addons')
  if (row.phase === 'failed') {
    return <p className="ao-bulkrow" data-phase="failed" role="alert" data-testid="bulk-row"><Icon name="alert-circle" aria-hidden="true" /> {t('bulk.failedRow')}{row.message ? `: ${row.message}` : ''}</p>
  }
  const icon = row.phase === 'done' ? 'check-circle' : row.phase === 'working' ? 'spinner' : 'circle'
  return <p className="ao-bulkrow" data-phase={row.phase} role="status" data-testid="bulk-row"><Icon name={icon} spin={row.phase === 'working'} aria-hidden="true" /> {t(`bulk.row.${row.phase}`)}</p>
}
