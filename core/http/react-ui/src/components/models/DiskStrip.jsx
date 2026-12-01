import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { gbLabel, fitStyle } from '../../utils/modelLedger'
import Icon from '../Icon'
import Popover from '../Popover'
import { Button } from '../ui'

// The host chip in the Models header: what is free on the models disk, as a
// number and a thin bar (amber when the disk is low: under 10 percent or under
// 20 GB free). With no disk report it names the memory instead.
//
// A click opens "Your host": the memory, the GPU (or that there is none) and
// the disk, the way into the cleanup review, and whatever the page adds under
// them (`children`, the recommendations on Explore).
//
//   disk       diskState(resources), or null when the server reports no disk
//   facts      [{ key, label, value, title? }] the memory and GPU lines
//   summary    the chip text when there is no disk ("32 GB memory")
//   onCleanup  opens the cleanup review; absent, the button is left out
export default function DiskStrip({ disk, facts = [], summary = '', onCleanup, children }) {
  const { t } = useTranslation('models')
  const triggerRef = useRef(null)
  const [open, setOpen] = useState(false)
  const popId = useId()
  if (!disk && !summary && facts.length === 0) return null
  const otherFraction = disk && disk.total > 0 ? disk.other / disk.total : 0
  const modelsFraction = disk && disk.total > 0 ? disk.models / disk.total : 0
  const close = () => setOpen(false)
  const chipText = disk ? t('disk.free', { amount: gbLabel(disk.free) }) : summary
  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className="ledger-disk"
        data-low={disk?.low ? 'true' : 'false'}
        data-testid="disk-strip"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? popId : undefined}
        aria-label={t('host.chipAria', { summary: (disk ? t('host.diskText', { free: gbLabel(disk.free), total: gbLabel(disk.total), low: disk.low ? t('disk.lowShort') : '' }) : summary).trim().replace(/\.$/, '') })}
        onClick={() => setOpen(v => !v)}
      >
        <Icon name={disk ? 'hard-drive' : 'memory'} className="ledger-disk__icon" />
        <span className="ledger-disk__free">{chipText}</span>
        {disk?.low && <span className="ledger-disk__low">{t('disk.low')}</span>}
        {disk && (
          <span className="ledger-disk__bar" aria-hidden="true">
            <span className="ledger-disk__fill ledger-disk__fill--other" style={fitStyle(otherFraction)} />
            <span className="ledger-disk__fill ledger-disk__fill--models" style={fitStyle(modelsFraction)} />
          </span>
        )}
      </button>
      <Popover anchor={triggerRef} open={open} onClose={close} ariaLabel={t('shelves.hostLabel')} className="host-pop" align="end" id={popId}>
        <div className="host-pop__body" data-testid="host-popover">
          <h2 className="host-pop__title">{t('shelves.hostLabel')}</h2>
          <dl className="host-pop__facts">
            {facts.map(f => (
              <div key={f.key} className="host-pop__fact" data-testid={`host-fact-${f.key}`}>
                <dt>{f.label}</dt>
                <dd title={f.title || undefined}>{f.value}</dd>
              </div>
            ))}
            {disk && (
              <div className="host-pop__fact" data-testid="host-fact-disk">
                <dt>{t('host.disk')}</dt>
                <dd>
                  {t('host.diskValue', { free: gbLabel(disk.free), total: gbLabel(disk.total) })}
                  {disk.low && <span className="ledger-disk__low"> {t('disk.low')}</span>}
                </dd>
              </div>
            )}
          </dl>
          {disk && (
            <span className="ledger-disk__bar host-pop__bar" data-low={disk.low ? 'true' : 'false'} aria-hidden="true">
              <span className="ledger-disk__fill ledger-disk__fill--other" style={fitStyle(otherFraction)} />
              <span className="ledger-disk__fill ledger-disk__fill--models" style={fitStyle(modelsFraction)} />
            </span>
          )}
          {disk && onCleanup && (
            <div className="host-pop__actions">
              <Button
                size="sm"
                icon="broom"
                data-testid="host-cleanup"
                // The chip takes the focus back first, so the cleanup sheet
                // returns it there when it closes.
                onClick={() => { close(); triggerRef.current?.focus({ preventScroll: true }); onCleanup() }}
              >
                {t('disk.freeUp')}
              </Button>
            </div>
          )}
          {children && <div className="host-pop__more">{children}</div>}
        </div>
      </Popover>
    </>
  )
}
