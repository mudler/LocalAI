/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The places an add-on may post to, on its page and in its setup panel, with
// the way to choose more. Every change here applies at once.
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ConfirmDialog from '../ConfirmDialog'
import { Button, Callout, EmptyState, LoadError, SkeletonRows } from '../ui'
import { chatConnectorsApi } from '../../utils/api'
import { pausedChannels } from './placesModel'
import GrantedRow from './GrantedRow'
import PausedRow from './PausedRow'
import StaleNotice from './StaleNotice'
import PlacePicker from './PlacePicker'
import '../addons/page/addonpage.css'
import './places.css'

export default function GrantedPlaces({ places, addonId, addonTitle, disabled, bindings, onChanged, onDropChannel, headingLevel = 3 }) {
  const { t } = useTranslation('addons')
  const { data, error } = places
  const [picking, setPicking] = useState(false)
  const [open, setOpen] = useState('')
  const [removing, setRemoving] = useState(null)
  const [failed, setFailed] = useState('')
  const [busy, setBusy] = useState(false)
  // The answer just picked, shown while it is being saved.
  const [picked, setPicked] = useState({})
  // Which add-on serves each connection, for "turn on its add-on".
  const [owners, setOwners] = useState({})
  const needOwners = Boolean(data?.grants.some((g) => g.reason === 'addon_off'))
  const heading = useId()
  const Heading = `h${headingLevel}`
  const paused = data ? pausedChannels(data, bindings) : []

  useEffect(() => {
    if (!needOwners) return
    chatConnectorsApi.list()
      .then((r) => setOwners(Object.fromEntries((r?.connectors || []).map((c) => [c.id, c.addon]))))
      .catch(() => {})
  }, [needOwners])

  const run = async (action) => {
    setBusy(true); setFailed('')
    try {
      await action()
    } catch (e) {
      setFailed(e.status === 403 ? t('delegation.ownSession') : e.message)
    } finally {
      setBusy(false)
    }
  }
  const write = (call) => run(async () => onChanged?.(await places.write(call)))
  const drop = (c) => run(async () => {
    await places.write({ op: 'dropChannel', binding: c.binding, channel: c.id })
    onDropChannel?.(c.binding, c.id)
  })
  const close = () => { setPicking(false); places.reload().then((n) => n && onChanged?.(n)) }
  const empty = data && data.grants.length === 0 && paused.length === 0

  return (
    <div className="pp-granted" data-testid="granted-places" aria-labelledby={heading} role="group">
      <div className="pp-granted__head">
        <div>
          <Heading className="pp-granted__title" id={heading}>{t('places.granted.title')}</Heading>
          <p className="ao-note">{t('places.granted.note')}</p>
        </div>
        {data && <Button size="sm" icon="plus" disabled={disabled} onClick={() => setPicking(true)} data-testid="choose-places">{t('places.granted.choose')}</Button>}
      </div>
      {!data && !error && <SkeletonRows count={2} label={t('places.loading')} />}
      {!data && error && <LoadError message={error.message} onRetry={() => places.reload()} />}
      <StaleNotice places={places} />
      {empty && (
        <EmptyState variant="unavailable" level={Math.min(6, headingLevel + 1)} testId="granted-empty"
          title={t('places.granted.emptyTitle')} body={t(data.bindings.length ? 'places.granted.emptyBody' : 'places.empty.body')} />
      )}
      {data && !empty && (
        <ul className="ao-rows">
          {paused.map((c) => <PausedRow key={`${c.binding}:${c.id}`} channel={c} data={data} busy={busy || disabled} onConfirm={() => write({ op: 'put', place: c.place, receives: true })} onRemove={drop} />)}
          {data.grants.map((g) => (
            <GrantedRow key={g.destinationId} grant={g} data={data} owner={owners[g.binding]} busy={busy} disabled={disabled}
              expanded={open === g.destinationId} onExpand={() => setOpen(open === g.destinationId ? '' : g.destinationId)}
              answer={picked[g.destinationId]} onTest={places.test} onVerified={() => places.reload()} onRemove={setRemoving}
              onTurnOn={(binding) => run(async () => { await chatConnectorsApi.enable(binding); await places.reload() })}
              onRetry={() => places.reload(true)}
              onAnswer={async (grant, answer) => {
                setPicked({ [grant.destinationId]: answer })
                await write({ op: 'put', place: grant.place, answer })
                setPicked({})
              }} />
          ))}
        </ul>
      )}
      {failed && <Callout tone="error" role="alert">{failed}</Callout>}
      {picking && <PlacePicker addonId={addonId} addonTitle={addonTitle} multiple inbox adding receives onClose={close} onPicked={close} />}
      {removing && (
        <ConfirmDialog
          open danger title={t('places.remove.title')} message={t('places.remove.message', { addon: addonTitle })}
          confirmLabel={t('places.remove.confirm')} cancelLabel={t('catalog.cancel')}
          onCancel={() => setRemoving(null)}
          onConfirm={() => { const g = removing; setRemoving(null); write({ op: 'delete', destinationId: g.destinationId }) }}
        />
      )}
    </div>
  )
}
