/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Button from '../ui/Button'
import StatusChip from '../ui/StatusChip'
import { apiUrl } from '../../utils/basePath'
import { AppIcon, ApprovalChip, BuiltinIcon, OperationChip, StateChip, UpdateChip, VersionText } from './AddonBits'
import AddonMenu from './AddonMenu'
import { addedByAddon, stateChip } from './addonState'
import { isLocalFile } from './fileInstall'

// The one state of a row, as a quiet chip: a running operation, a decision
// waiting for an administrator, a failure, a connection that needs setup, an
// update, else the process state. Shared by the list and the table.
export function rowFacts({ tile, attention = '', needsSetup = false, updateVersion = '', waitingApproval = false, upgrading = null }) {
  const app = tile.app
  const updating = Boolean(app && !app.operation && !upgrading && !waitingApproval && (app.update === 'update-pending' || updateVersion))
  const setup = Boolean(app && needsSetup && !app.operation && !upgrading && !waitingApproval && attention !== 'failed')
  return { app, updating, setup }
}

export function RowState({ tile, attention = '', needsSetup = false, updateVersion = '', waitingApproval = false, upgrading = null }) {
  const { t } = useTranslation('addons')
  const { app, updating, setup } = rowFacts({ tile, attention, needsSetup, updateVersion, waitingApproval, upgrading })
  if (!app) return null
  if (app.operation || upgrading) return <OperationChip app={app} upgrading={upgrading} className="ao-tile__state" />
  if (waitingApproval) return <ApprovalChip />
  if (attention === 'failed') return <StateChip app={app} className="ao-tile__state" />
  if (setup) return <span className="ao-state ao-tile__state" data-state="needs-setup" data-tone="warn" data-testid="needs-setup-chip"><StatusChip tone="warn" label={t('state.needsSetup')} quiet /></span>
  if (updating) return <UpdateChip version={updateVersion} />
  return <StateChip app={app} className="ao-tile__state" />
}

// The one action of a row. A failure, a missing setup or an approval that
// waits leads to the details (or the approval) and is the one filled button, as
// it is the decision; an update the administrator can start is the upgrade
// control; a running page opens.
export function RowAction({ tile, attention = '', needsSetup = false, waitingApproval = false, upgrade = null, upgradeInline = false, onOpenDetail, onApprove, busy = false }) {
  const { t } = useTranslation('addons')
  const { t: tn } = useTranslation('nav')
  const title = tile.titleKey ? tn(tile.titleKey) : tile.title
  const app = tile.app
  const setup = Boolean(app && needsSetup && !app.operation && attention !== 'failed')
  if (attention === 'failed' || setup) {
    return <Button size="sm" variant={setup ? 'primary' : 'secondary'} onClick={() => onOpenDetail(tile.id)} aria-label={t(setup ? 'card.setUpNamed' : 'card.reviewNamed', { name: title })} data-testid="tile-fix">{t(setup ? 'card.setUp' : 'card.review')}</Button>
  }
  if (waitingApproval && onApprove) {
    return <Button size="sm" variant="primary" disabled={busy} onClick={() => onApprove(tile.id)} aria-label={t('hostAccess.waiting.reviewNamed', { name: title })} data-testid="tile-approve">{t('card.review')}</Button>
  }
  if (upgrade && upgradeInline) return <span className="ao-tile__act" data-testid="tile-upgrade">{upgrade}</span>
  if (tile.target) return <Button size="sm" to={tile.target} aria-label={t('card.openNamed', { name: title })}>{t('apps.open')}</Button>
  return null
}

// One installed add-on as a row: its icon, its name with one plain state, one
// line of what it does, and a quiet line of facts (page, tools, version). The
// row body selects the add-on (its details open beside the list). On the right
// is the one action that fits the state, and the overflow menu with Pin,
// reordering, Details and Remove. The state is one chip: a running operation,
// a decision waiting for an administrator, an update, a connection that needs
// setup, else the process state.
export default function AddonRow({ tile, pinned, attention = '', needsSetup = false, updateVersion = '', waitingApproval = false, sourceId = '', onPin, onMove, onOpenDetail, onApprove, approveBusy = false, onRemove, upgrade, upgradeInline = false, upgrading = null, operation = null }) {
  const { t } = useTranslation('addons')
  const { t: tn } = useTranslation('nav')
  const title = tile.titleKey ? tn(tile.titleKey) : tile.title
  const app = tile.app
  const added = app ? addedByAddon(app) : { page: tile.source === 'builtin', tools: 0 }
  const { setup } = rowFacts({ tile, attention, needsSetup, updateVersion, waitingApproval, upgrading })
  const stateText = !app ? t('meta.builtin') : setup ? t('state.needsSetup') : t(`state.${stateChip(app).key}`)
  const action = (
    <RowAction tile={tile} attention={attention} needsSetup={needsSetup} waitingApproval={waitingApproval} upgrade={upgrade} upgradeInline={upgradeInline} onOpenDetail={onOpenDetail} onApprove={onApprove} busy={approveBusy} />
  )

  return (
    <li className="ao-tile" data-testid="addon-tile" data-app={tile.id} data-state={tile.state} data-attention={attention || (setup ? 'setup' : undefined)}>
      <button
        type="button"
        className="ao-tile__open"
        aria-label={`${title}, ${stateText}`}
        onClick={() => onOpenDetail(tile.id)}
      >
        {tile.source === 'builtin'
          ? <BuiltinIcon name={tile.iconName} size={40} />
          : <AppIcon src={tile.icon ? apiUrl(tile.icon) : ''} id={tile.id} name={title} size={40} />}
        <span className="ao-tile__text">
          <span className="ao-tile__head">
            <span className="ao-tile__title">{title}</span>
            <RowState tile={tile} attention={attention} needsSetup={needsSetup} updateVersion={updateVersion} waitingApproval={waitingApproval} upgrading={upgrading} />
          </span>
          {tile.description && <span className="ao-tile__desc">{tile.description}</span>}
          <span className="ao-meta">
            {(added.page || added.tools > 0) && (
              <span className="ao-meta__group" data-testid="tile-adds">
                {added.page && <span className="ao-meta__item"><Icon name="file" aria-hidden="true" /> {t('card.addsPage')}</span>}
                {added.tools > 0 && <span className="ao-meta__item"><Icon name="wrench" aria-hidden="true" /> {t('card.chatTools', { count: added.tools })}</span>}
              </span>
            )}
            {!app && <span className="ao-meta__item">{t('meta.builtinLong')}</span>}
            {app && <span className="ao-meta__item"><VersionText version={app.version} /></span>}
            {app && isLocalFile(sourceId) && <span className="ao-meta__item" data-source={sourceId}><Icon name="shield" aria-hidden="true" /> {t('file.badge')}</span>}
          </span>
        </span>
      </button>
      <div className="ao-tile__side">
        {action}
        <AddonMenu
          name={title}
          pinned={pinned}
          onPin={() => onPin(tile.id)}
          onMove={pinned ? (delta) => onMove(tile.id, delta) : undefined}
          onDetails={() => onOpenDetail(tile.id)}
          onRemove={onRemove && app ? () => onRemove(tile) : undefined}
        />
      </div>
      {upgrade && !upgradeInline && <div className="ao-tile__upgrade" data-testid="tile-upgrade">{upgrade}</div>}
      {operation && <div className="ao-tile__op">{operation}</div>}
    </li>
  )
}
