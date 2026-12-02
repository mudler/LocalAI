import { useState } from 'react'
import { useLoadedModel } from '../../../hooks/useLoadedModel'
import { countSwitches, hasGpuDevice, splitSwitches, switchReport } from '../../../utils/engineDefaults'
import { PATCHES_SET, CUSTOM_PROFILE, readItem, readProfile } from '../../../utils/engineSettings'
import Icon from '../../Icon'
// eslint-disable-next-line no-unused-vars
import EngineField from './EngineField'
// eslint-disable-next-line no-unused-vars
import PatchesProfile from './PatchesProfile'

// The body of the LocalAI speed patches group: what the loaded model detected,
// the profile choice, and the switches folded away. With a report the switches
// for this hardware come first and the ones it does not use are folded below;
// without one every switch is listed with the schema's own words.
export default function PatchSwitches({ t, schema, items, model, values, onPick, onWrite, onValidity, readOnly }) {
  const { status, defaults } = useLoadedModel(model)
  const gpu = defaults ? hasGpuDevice(defaults) : true
  const { relevant, unused } = splitSwitches(defaults, items)
  const known = Boolean(defaults?.switches.size)
  const counts = countSwitches(defaults, items)
  const set = items.filter(i => readItem(values, i) !== undefined).length
  // A model with switches set one by one, or fixed by the server, opens with
  // them in view. Later the person's own click decides.
  const [open, setOpen] = useState(() => schema.patchProfiles.length > 0
    && readProfile(schema, values, { set: PATCHES_SET }) === CUSTOM_PROFILE)
  const pinned = items.some(i => switchReport(defaults, i.option)?.kind === 'environment')

  const device = (d) => {
    const words = d.memory ? t(`engineSettings.patches.memory.${d.memory}`, { name: d.name }) : d.name
    return d.generation ? `${words} (${d.generation})` : words
  }

  const field = (item) => (
    <EngineField
      key={item.id}
      item={item}
      values={values}
      onWrite={onWrite}
      onValidity={onValidity}
      readOnly={readOnly}
      patch={{ report: switchReport(defaults, item.option), gpu }}
    />
  )

  const fold = (className, testId, title, list, props = {}) => (
    <details className={`rt-switches ${className}`.trim()} data-testid={testId} {...props}>
      <summary className="rt-switches__summary" data-testid={`${testId}-toggle`}>
        <Icon name="chevron-right" className="rt-group__chevron" />
        <span>{title}</span>
      </summary>
      <div className="rt-group__grid">{list.map(field)}</div>
    </details>
  )

  return (
    <>
      {defaults?.devices.length > 0 && (
        <p className="rt-detected" data-testid="rt-detected">
          <Icon name="cpu" />
          <span>{t('engineSettings.patches.detected', { devices: defaults.devices.map(device).join('; ') })}</span>
        </p>
      )}
      {status === 'unloaded' && (
        <p className="rt-detected rt-detected--none" data-testid="rt-not-loaded">
          <Icon name="info" />
          <span>{t('engineSettings.patches.notLoaded')}</span>
        </p>
      )}
      {schema.patchProfiles.length > 0 && (
        <PatchesProfile schema={schema} values={values} onPick={onPick} readOnly={readOnly} />
      )}
      {(known || set > 0) && (
        <p className="dk-hint rt-group__lead" data-testid="rt-switch-summary">
          {[
            known && t('engineSettings.patches.counts', { on: counts.on, off: counts.off, unused: counts.unused }),
            set > 0 && t('engineSettings.patches.setHere', { count: set }),
          ].filter(Boolean).join(' ')}
        </p>
      )}
      {fold('', 'rt-switches',
        t(`engineSettings.patches.${!known ? 'all' : gpu ? 'forGpu' : 'forHardware'}`, { count: relevant.length }),
        relevant, { open: open || pinned, onToggle: e => setOpen(e.currentTarget.open) })}
      {unused.length > 0 && fold('rt-switches--unused', 'rt-switches-unused',
        // "On this hardware" would be wrong for a switch the load mode rules out.
        t(`engineSettings.patches.${unused.some(i => switchReport(defaults, i.option).reason) ? 'unusedHere' : 'unused'}`, { count: unused.length }),
        unused)}
    </>
  )
}
