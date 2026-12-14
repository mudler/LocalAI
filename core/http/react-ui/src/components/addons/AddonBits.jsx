import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import StatusChip from '../ui/StatusChip'
import Button from '../ui/Button'
import Callout from '../ui/Callout'
import { addedByEntry, hueOf, monogram, operationOf, stateChip, versionLabel } from './addonState'
import { installSteps } from './installSteps'
import './addons.css'

// The process state of an add-on as a quiet chip: one state, a dot and its
// word, with the tone of the shared vocabulary. The colour is never the only
// signal, and the label names what it is the state of.
const CHIP_STATUS = { running: 'running', starting: 'starting', failed: 'failed', stopped: 'stopped', 'update-pending': 'update-ready' }

export function StateChip({ app, className = '' }) {
  const { t } = useTranslation('addons')
  const chip = stateChip(app)
  const text = t(`state.${chip.key}`)
  return (
    <span className={`ao-state ${className}`.trim()} data-tone={chip.tone} data-state={chip.key} role="img" aria-label={t('state.label', { state: text })}>
      <StatusChip status={CHIP_STATUS[chip.key]} label={text} quiet />
    </span>
  )
}

// The operation the owner runs on an add-on now ("Upgrading… Downloading and
// checking"). It is separate from the process state: the old generation can
// keep running while the next one is fetched and checked.
export function OperationChip({ app, className = '', upgrading = null }) {
  const { t } = useTranslation('addons')
  // An upgrade this browser follows tells its state before the owner's own
  // list does: waiting for a slot, or at work.
  const op = operationOf(app) || (upgrading ? { kind: 'upgrade', phase: upgrading.phase === 'queued' ? 'queued' : 'working', since: '' } : null)
  if (!op) return null
  const text = `${t(`operation.kind.${op.kind}`)} · ${t(`operation.phase.${op.phase}`)}`
  return (
    <span className={`ao-state ${className}`.trim()} data-tone="accent" data-testid="operation-chip" data-operation={op.kind} data-phase={op.phase} role="img" aria-label={t('operation.label', { operation: text })}>
      <StatusChip status="starting" label={text} quiet />
    </span>
  )
}

// The mark of an update the owner's check found. It is a separate chip from the
// process state: an add-on can be running and have an update pending. With the
// version known (administrators), the chip names it.
export function UpdateChip({ version }) {
  const { t } = useTranslation('addons')
  const text = version ? t('state.updateTo', { version }) : t('state.update-pending')
  return (
    <span className="ao-state" data-tone="accent" data-state="update-pending" data-testid="update-chip" role="img" aria-label={t('state.label', { state: text })} title={text}>
      <StatusChip status="update-ready" label={text} quiet />
    </span>
  )
}

// An upgrade that waits for the administrator to approve the host access the new
// version asks for. The old version keeps running.
export function ApprovalChip() {
  const { t } = useTranslation('addons')
  const text = t('hostAccess.chip')
  return (
    <span className="ao-state" data-tone="warn" data-state="approval-pending" data-testid="approval-chip" role="img" aria-label={t('state.label', { state: text })}>
      <StatusChip status="update-available" label={text} quiet />
    </span>
  )
}

// The identity tile of an add-on: its icon from the host's own icon route. When
// the host has no file to serve (the add-on is not installed yet, or the file
// does not load) the tile is drawn here: a colour from the id and the first
// letter of the name. The same rounded tile either way, so a list never mixes shapes. Never
// a remote address: the server sends only a same-origin path.
export function AppIcon({ src, id, name, size = 36 }) {
  const [failed, setFailed] = useState(false)
  if (src && src.startsWith('/') && !failed) {
    return <img className="ao-icon" data-size={size} src={src} alt="" width={size} height={size} loading="lazy" decoding="async" onError={() => setFailed(true)} />
  }
  return (
    <span className="ao-icon ao-icon--mark" data-size={size} data-hue={hueOf(id || name)} aria-hidden="true">
      {monogram(name || id)}
    </span>
  )
}

// The glyph of an add-on: the mark of its icon without the tile, drawn as a
// mask in the current text colour, so it follows the theme, hover and the
// disabled state like the host's own icons. Used where a coloured tile would
// stand out among plain glyphs, such as the chat composer buttons. Without a
// glyph, or when it does not load, it is the outlined letter of AppIcon,
// never the tile. Only a same-origin path is accepted.
const GLYPH_PATH = /^\/[A-Za-z0-9_\-./?=&%]*$/

export function AddonGlyph({ src, id, name, size = 20 }) {
  const usable = typeof src === 'string' && GLYPH_PATH.test(src)
  const [failed, setFailed] = useState('')
  useEffect(() => {
    if (!usable) return undefined
    // A mask reports no load error, so an image of the same URL tells.
    const probe = new Image()
    probe.onerror = () => setFailed(src)
    probe.src = src
    return () => { probe.onerror = null }
  }, [src, usable])
  // The URL is runtime data, so it reaches the style sheet as a custom
  // property (see .ao-glyph in addons.css).
  const setMask = useCallback((el) => { el?.style.setProperty('--ad-glyph', `url("${src}")`) }, [src])
  if (!usable || failed === src) return <AppIcon src="" id={id} name={name} size={size} />
  return <span ref={setMask} className="ao-glyph" data-size={size} aria-hidden="true" data-glyph={src} />
}

// A built-in page add-on: its own glyph on the neutral tile.
export function BuiltinIcon({ name, size = 36 }) {
  return <span className="ao-icon ao-icon--glyph" data-size={size} aria-hidden="true"><Icon name={name} /></span>
}

// A version as a meta item: "v1.2.0", or a quiet "Development build" chip.
export function VersionText({ version }) {
  const { t } = useTranslation('addons')
  const v = versionLabel(version)
  if (!v.text) return null
  if (v.dev) return <span className="ao-dev" title={v.text}>{t('meta.devBuild')}</span>
  return <span className="ao-version" title={v.text}>{v.text}</span>
}

// The warning for an add-on that does not come from the official library.
// See untrustedSource for when it shows. When the library pins a signer (see
// signedBy) the notice says who signed it and that LocalAI did not review it;
// the warning still applies, so the install confirmation stays.
export function UntrustedNotice({ library, signer = '', testId = 'untrusted-source' }) {
  const { t } = useTranslation('addons')
  if (signer) return <Callout tone="warn" testId={testId} data-signer={signer}>{t('hostAccess.signedNotReviewed', { signer })}</Callout>
  return <Callout tone="warn" testId={testId}>{t('hostAccess.notOfficialWarning', { library })}</Callout>
}

// What a library entry adds, before it is installed: "Adds a page" when it has
// a main page, "Adds N tools" when it declares chat tools. It shows nothing
// for an entry that says neither.
export function EntryAdds({ entry }) {
  const { t } = useTranslation('addons')
  const adds = addedByEntry(entry)
  if (!adds.page && adds.tools === 0) return null
  return (
    <p className="ao-meta" data-testid="entry-adds-line">
      {adds.page && <span className="ao-meta__item"><Icon name="file" aria-hidden="true" /> {t('card.addsPage')}</span>}
      {adds.tools > 0 && <span className="ao-meta__item" data-testid="entry-tools"><Icon name="wrench" aria-hidden="true" /> {t('card.addsTools', { count: adds.tools })}</span>}
    </p>
  )
}

// A small fact chip: platform, signature policy and so on.
export function Fact({ icon, children, tone }) {
  return (
    <span className="ao-fact" data-tone={tone}>
      {icon && <Icon name={icon} aria-hidden="true" />}
      {children}
    </span>
  )
}

// An action whose outcome the owner has not confirmed. The earlier operation
// may still be applied, so the page offers to read it again (never to submit it
// again) or to dismiss it; no other action on the add-on is sent until then.
export function UnknownNotice({ addonId, actions, className = 'ao-entry__note' }) {
  const { t } = useTranslation('addons')
  const key = actions.unknown[addonId]?.key
  const checking = key ? actions.state[key]?.phase === 'working' : false
  return (
    <div className={`${className} ao-unknown`} data-tone="error" role="alert" data-testid="unknown-outcome">
      <span>{t('actions.unknown')}</span>
      <span className="ao-unknown__acts">
        <Button size="sm" icon="refresh" busy={checking} disabled={checking} onClick={() => actions.checkStatus(addonId)}>{t('actions.checkStatus')}</Button>
        <Button size="sm" variant="ghost" disabled={checking} onClick={() => actions.dismiss(addonId)}>{t('actions.dismiss')}</Button>
      </span>
    </div>
  )
}

// The steps of a backend install and where the job is among them. The host
// names the step; the page marks the ones before it as left, the one it is in
// as running and the one that failed as failed. The text says it as well as
// the mark does.
export function InstallSteps({ job, signed }) {
  const { t } = useTranslation('addons')
  const steps = installSteps(job, { signed })
  return (
    <ol className="ao-steps" data-testid="install-steps" aria-label={t('install.stepsLabel')}>
      {steps.map(step => (
        <li key={step.id} className="ao-steps__item" data-step={step.id} data-state={step.state}>
          <Icon name={step.state === 'done' ? 'check-circle' : step.state === 'failed' ? 'alert-circle' : step.state === 'active' ? 'spinner' : 'circle'} spin={step.state === 'active'} />
          <span>{t(`install.step.${step.id}`)}</span>
          {step.progress !== undefined && <span className="ao-steps__pct dk-mono">{step.progress}%</span>}
          <span className="dk-sr-only">{t(`install.state.${step.state}`)}</span>
        </li>
      ))}
    </ol>
  )
}
